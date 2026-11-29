package main

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Общее для пати-игр в группе («Рисуй и угадывай», викторина): одна запись на группу,
// игроки, хозяин, тайное поле secret (не видно через API), действия через /api/wc/<игра>/<действие>.

type partyBody struct {
	Game    string          `json:"game"`
	Chat    string          `json:"chat"`
	Text    string          `json:"text"`
	Index   int             `json:"index"`
	Cat     string          `json:"cat"`
	Clear   bool            `json:"clear"`
	Strokes json.RawMessage `json:"strokes"`
}

type partySpec struct {
	col        string                              // коллекция
	prefix     string                              // /api/wc/draw
	statuses   []string                            // первый — лобби, последний — итог
	min, max   int                                 // игроков
	invite     string                              // сообщение в группу при создании
	advance    func(g *core.Record, now time.Time) // переходы по времени
	onFinished func(app core.App, g *core.Record)  // игра закончилась — достижения
	extra      func(col *core.Collection, users *core.Collection)
}

func ensurePartySchema(app core.App, sp partySpec) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	chats, err := app.FindCollectionByNameOrId("chats")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId(sp.col)
	if err != nil {
		col = core.NewBaseCollection(sp.col)
		col.Fields.Add(&core.RelationField{Name: "chat", CollectionId: chats.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "host", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "players", CollectionId: users.Id, MaxSelect: sp.max})
		col.Fields.Add(&core.SelectField{Name: "status", Values: sp.statuses, MaxSelect: 1, Required: true})
		col.Fields.Add(&core.NumberField{Name: "round", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "ends", OnlyInt: true})
		col.Fields.Add(&core.JSONField{Name: "scores", MaxSize: 8 << 10})
		col.Fields.Add(&core.JSONField{Name: "secret", MaxSize: 64 << 10, Hidden: true})
		if sp.extra != nil {
			sp.extra(col, users)
		}
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	}
	col.ListRule = types.Pointer(ruleMsgMember)
	col.ViewRule = types.Pointer(ruleMsgMember)
	col.CreateRule, col.UpdateRule, col.DeleteRule = nil, nil, nil
	return app.Save(col)
}

func partyScores(r *core.Record) map[string]int {
	m := map[string]int{}
	_ = json.Unmarshal([]byte(r.GetString("scores")), &m)
	if m == nil {
		m = map[string]int{}
	}
	return m
}

// partyLeader — у кого больше всего очков (пусто, если ничья или нет очков).
func partyLeader(scores map[string]int) string {
	best, bestN, tie := "", 0, false
	for u, n := range scores {
		switch {
		case n > bestN:
			best, bestN, tie = u, n, false
		case n == bestN && n > 0:
			tie = true
		}
	}
	if tie {
		return ""
	}
	return best
}

func registerPartyRoutes(se *core.ServeEvent, sp partySpec, actions map[string]func(tx core.App, g *core.Record, me string, b partyBody) error) {
	r := se.Router
	auth := apis.RequireAuth("users")
	lobby, final := sp.statuses[0], sp.statuses[len(sp.statuses)-1]

	load := func(tx core.App, id, me string) (*core.Record, error) {
		g, err := tx.FindRecordById(sp.col, id)
		if err != nil {
			return nil, apis.NewNotFoundError("Игра не найдена", nil)
		}
		if _, ok := memberOf(tx, g.GetString("chat"), me); !ok {
			return nil, apis.NewForbiddenError("Ты не в этой группе", nil)
		}
		return g, nil
	}

	act := func(name string, fn func(tx core.App, g *core.Record, me string, b partyBody) error) {
		r.POST(sp.prefix+"/"+name, func(e *core.RequestEvent) error {
			var b partyBody
			if err := e.BindBody(&b); err != nil || b.Game == "" {
				return e.BadRequestError("Не указана игра", nil)
			}
			me := e.Auth.Id
			deleted := false
			var finished *core.Record
			err := e.App.RunInTransaction(func(tx core.App) error {
				g, err := load(tx, b.Game, me)
				if err != nil {
					return err
				}
				was := g.GetString("status")
				if sp.advance != nil {
					sp.advance(g, time.Now())
				}
				if err := fn(tx, g, me, b); err != nil {
					return err
				}
				if sp.advance != nil {
					sp.advance(g, time.Now())
				}
				if g.GetString("host") == "" {
					deleted = true
					return tx.Delete(g)
				}
				if was != final && g.GetString("status") == final {
					finished = g
				}
				return tx.Save(g)
			})
			if err != nil {
				return err
			}
			if finished != nil && sp.onFinished != nil {
				sp.onFinished(e.App, finished)
			}
			return e.JSON(http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
		}).Bind(auth)
	}

	r.POST(sp.prefix+"/create", func(e *core.RequestEvent) error {
		var b partyBody
		if err := e.BindBody(&b); err != nil || b.Chat == "" {
			return e.BadRequestError("Не указана группа", nil)
		}
		me := e.Auth.Id
		chat, ok := memberOf(e.App, b.Chat, me)
		if !ok {
			return e.ForbiddenError("Ты не в этой группе", nil)
		}
		if !chat.GetBool("is_group") {
			return e.BadRequestError("Это игра для группы", nil)
		}
		if old, err := e.App.FindFirstRecordByFilter(sp.col, "chat = {:c}", dbx.Params{"c": b.Chat}); err == nil {
			return e.JSON(http.StatusOK, map[string]any{"id": old.Id, "existing": true})
		}
		col, err := e.App.FindCollectionByNameOrId(sp.col)
		if err != nil {
			return err
		}
		g := core.NewRecord(col)
		g.Set("chat", b.Chat)
		g.Set("host", me)
		g.Set("players", []string{me})
		g.Set("status", lobby)
		g.Set("round", 0)
		g.Set("scores", map[string]int{})
		if err := e.App.Save(g); err != nil {
			return err
		}
		if msgs, err := e.App.FindCollectionByNameOrId("messages"); err == nil && sp.invite != "" {
			m := core.NewRecord(msgs)
			m.Set("chat", b.Chat)
			m.Set("author", me)
			m.Set("text", sp.invite)
			_ = e.App.Save(m)
		}
		return e.JSON(http.StatusOK, map[string]any{"id": g.Id})
	}).Bind(auth)

	act("join", func(tx core.App, g *core.Record, me string, b partyBody) error {
		players := g.GetStringSlice("players")
		if contains(players, me) {
			return nil
		}
		if len(players) >= sp.max {
			return apis.NewBadRequestError("Игроков уже максимум", nil)
		}
		g.Set("players", append(players, me))
		return nil
	})
	act("leave", func(tx core.App, g *core.Record, me string, b partyBody) error {
		players := spyRemove(g.GetStringSlice("players"), me)
		g.Set("players", players)
		if g.GetString("host") == me {
			if len(players) == 0 {
				g.Set("host", "")
			} else {
				g.Set("host", players[0])
			}
		}
		st := g.GetString("status")
		if st != lobby && st != final && len(players) < sp.min {
			g.Set("status", final)
			g.Set("ends", 0)
		}
		return nil
	})
	act("close", func(tx core.App, g *core.Record, me string, b partyBody) error {
		if g.GetString("host") != me {
			return apis.NewForbiddenError("Закрыть может только хозяин игры", nil)
		}
		g.Set("host", "")
		return nil
	})
	act("tick", func(tx core.App, g *core.Record, me string, b partyBody) error { return nil })
	for name, fn := range actions {
		act(name, fn)
	}
}

// partyCleanup: брошенные игры (6 часов без действий) удаляем.
func partyCleanup(app core.App, col string) {
	old := time.Now().Add(-6 * time.Hour).UTC().Format(types.DefaultDateLayout)
	if stale, err := app.FindRecordsByFilter(col, "updated < {:t}", "", 100, 0, dbx.Params{"t": old}); err == nil {
		for _, r := range stale {
			_ = app.Delete(r)
		}
	}
}
