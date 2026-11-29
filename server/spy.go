package main

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// «Шпион» — пати-игра в группе Winter Chat. Одна запись spy_games на группу.
// Кто шпион и какая локация — в скрытом поле secret: его не видно через API и realtime,
// каждый получает только свою карточку через /api/wc/spy/card.

const (
	spyMinPlayers = 3
	spyMaxPlayers = 12
)

type spySecret struct {
	spyRound
	Votes map[string]string `json:"votes"`
}

func ensureSpySchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	chats, err := app.FindCollectionByNameOrId("chats")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("spy_games")
	if err != nil {
		col = core.NewBaseCollection("spy_games")
		col.Fields.Add(&core.RelationField{Name: "chat", CollectionId: chats.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "host", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "players", CollectionId: users.Id, MaxSelect: spyMaxPlayers})
		col.Fields.Add(&core.SelectField{Name: "status", Values: []string{"lobby", "playing", "voting", "done"}, MaxSelect: 1, Required: true})
		col.Fields.Add(&core.NumberField{Name: "minutes", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "ends", OnlyInt: true}) // мс с 1970 года, когда кончается раунд
		col.Fields.Add(&core.NumberField{Name: "round", OnlyInt: true})
		col.Fields.Add(&core.RelationField{Name: "first", CollectionId: users.Id, MaxSelect: 1})
		col.Fields.Add(&core.JSONField{Name: "voted", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "scores", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "result", MaxSize: 16 << 10})
		col.Fields.Add(&core.JSONField{Name: "secret", MaxSize: 16 << 10, Hidden: true})
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	}
	col.ListRule = types.Pointer(ruleMsgMember)
	col.ViewRule = types.Pointer(ruleMsgMember)
	// Менять игру можно только через /api/wc/spy/… — там сервер следит за правилами.
	col.CreateRule = nil
	col.UpdateRule = nil
	col.DeleteRule = nil
	return app.Save(col)
}

func spyReadSecret(r *core.Record) spySecret {
	var s spySecret
	_ = json.Unmarshal([]byte(r.GetString("secret")), &s)
	if s.Roles == nil {
		s.Roles = map[string]string{}
	}
	if s.Votes == nil {
		s.Votes = map[string]string{}
	}
	return s
}

func spyScores(r *core.Record) map[string]int {
	m := map[string]int{}
	_ = json.Unmarshal([]byte(r.GetString("scores")), &m)
	if m == nil {
		m = map[string]int{}
	}
	return m
}

func spyVotedList(s spySecret) []string {
	out := []string{}
	for k := range s.Votes {
		out = append(out, k)
	}
	return out
}

func spyRemove(list []string, v string) []string {
	out := []string{}
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// spyTimeUp: раунд кончился по времени — переходим к голосованию.
func spyTimeUp(r *core.Record) bool {
	if r.GetString("status") == "playing" && r.GetInt("ends") > 0 && time.Now().UnixMilli() >= int64(r.GetInt("ends")) {
		r.Set("status", "voting")
		return true
	}
	return false
}

// spyFinish: итог раунда и очки (шпион +2, каждый мирный +1).
func spyFinish(r *core.Record, s spySecret, winner, why, guess, chosen string) {
	scores := spyScores(r)
	switch winner {
	case "spy":
		scores[s.Spy] += 2
	case "civ":
		for p := range s.Roles {
			scores[p]++
		}
	}
	loc := ""
	if s.Loc >= 0 && s.Loc < len(spyLocations) {
		loc = spyLocations[s.Loc].Name
	}
	r.Set("scores", scores)
	r.Set("result", map[string]any{
		"winner": winner, "why": why, "spy": s.Spy, "location": loc,
		"guess": guess, "chosen": chosen, "votes": s.Votes, "roles": s.Roles,
	})
	r.Set("status", "done")
	r.Set("ends", 0)
}

// spyTryVerdict: все проголосовали — считаем.
func spyTryVerdict(r *core.Record, s spySecret, force bool) {
	players := r.GetStringSlice("players")
	all := true
	for _, p := range players {
		if _, ok := s.Votes[p]; !ok {
			all = false
		}
	}
	if !all && !force {
		return
	}
	winner, why, chosen := spyVerdict(s.Votes, s.Spy)
	spyFinish(r, s, winner, why, "", chosen)
}

func spyDealRound(r *core.Record) {
	players := r.GetStringSlice("players")
	prev := spyReadSecret(r)
	avoid := -1
	if r.GetInt("round") > 0 {
		avoid = prev.Loc
	}
	// Свой генератор на каждую раздачу: общий rand.Rand нельзя трогать из разных запросов сразу.
	round := spyDeal(players, avoid, rand.New(rand.NewSource(time.Now().UnixNano())))
	mins := r.GetInt("minutes")
	if mins < 3 || mins > 20 {
		mins = 8
	}
	r.Set("secret", spySecret{spyRound: round, Votes: map[string]string{}})
	r.Set("status", "playing")
	r.Set("round", r.GetInt("round")+1)
	r.Set("first", round.First)
	r.Set("voted", []string{})
	r.Set("result", nil)
	r.Set("ends", time.Now().Add(time.Duration(mins)*time.Minute).UnixMilli())
}

func registerSpyRoutes(se *core.ServeEvent) {
	r := se.Router
	auth := apis.RequireAuth("users")

	type body struct {
		Game     string `json:"game"`
		Chat     string `json:"chat"`
		Minutes  int    `json:"minutes"`
		Target   string `json:"target"`
		Location string `json:"location"`
	}

	// load: игра + проверка, что ты в этой группе.
	load := func(tx core.App, id, me string) (*core.Record, error) {
		g, err := tx.FindRecordById("spy_games", id)
		if err != nil {
			return nil, apis.NewNotFoundError("Игра не найдена", nil)
		}
		if _, ok := memberOf(tx, g.GetString("chat"), me); !ok {
			return nil, apis.NewForbiddenError("Ты не в этой группе", nil)
		}
		return g, nil
	}

	// act: общая обёртка «прочитать → изменить → сохранить» в одной транзакции.
	act := func(path string, fn func(tx core.App, g *core.Record, me string, b body) error) {
		r.POST(path, func(e *core.RequestEvent) error {
			var b body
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
				spyTimeUp(g)
				wasDone := g.GetString("status") == "done"
				if err := fn(tx, g, me, b); err != nil {
					return err
				}
				if !wasDone && g.GetString("status") == "done" {
					finished = g
				}
				if g.GetString("host") == "" {
					deleted = true
					return tx.Delete(g)
				}
				return tx.Save(g)
			})
			if err != nil {
				return err
			}
			if finished != nil && !deleted {
				res := jsonMap(finished, "result")
				winner, _ := res["winner"].(string)
				achievementsAfterSpy(e.App, spyReadSecret(finished), winner)
			}
			return e.JSON(http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
		}).Bind(auth)
	}

	// Создать игру в группе (или открыть уже существующую).
	r.POST("/api/wc/spy/create", func(e *core.RequestEvent) error {
		var b body
		if err := e.BindBody(&b); err != nil || b.Chat == "" {
			return e.BadRequestError("Не указана группа", nil)
		}
		me := e.Auth.Id
		chat, ok := memberOf(e.App, b.Chat, me)
		if !ok {
			return e.ForbiddenError("Ты не в этой группе", nil)
		}
		if !chat.GetBool("is_group") {
			return e.BadRequestError("Шпион играется в группе — нужно минимум 3 человека", nil)
		}
		if old, err := e.App.FindFirstRecordByFilter("spy_games", "chat = {:c}", dbx.Params{"c": b.Chat}); err == nil {
			return e.JSON(http.StatusOK, map[string]any{"id": old.Id, "existing": true})
		}
		col, err := e.App.FindCollectionByNameOrId("spy_games")
		if err != nil {
			return err
		}
		mins := b.Minutes
		if mins < 3 || mins > 20 {
			mins = 8
		}
		g := core.NewRecord(col)
		g.Set("chat", b.Chat)
		g.Set("host", me)
		g.Set("players", []string{me})
		g.Set("status", "lobby")
		g.Set("minutes", mins)
		g.Set("round", 0)
		g.Set("scores", map[string]int{})
		if err := e.App.Save(g); err != nil {
			return err
		}
		// Позвать всех в группе сообщением.
		if msgs, err := e.App.FindCollectionByNameOrId("messages"); err == nil {
			m := core.NewRecord(msgs)
			m.Set("chat", b.Chat)
			m.Set("author", me)
			m.Set("text", "🕵️ Играем в «Шпиона»! Заходи: меню чата (⋮) → «Шпион».")
			_ = e.App.Save(m)
		}
		return e.JSON(http.StatusOK, map[string]any{"id": g.Id})
	}).Bind(auth)

	act("/api/wc/spy/join", func(tx core.App, g *core.Record, me string, b body) error {
		players := g.GetStringSlice("players")
		if contains(players, me) {
			return nil
		}
		if g.GetString("status") != "lobby" && g.GetString("status") != "done" {
			return apis.NewBadRequestError("Раунд уже идёт — подожди следующего", nil)
		}
		if len(players) >= spyMaxPlayers {
			return apis.NewBadRequestError("В игре уже 12 человек", nil)
		}
		g.Set("players", append(players, me))
		return nil
	})

	act("/api/wc/spy/leave", func(tx core.App, g *core.Record, me string, b body) error {
		players := g.GetStringSlice("players")
		if !contains(players, me) {
			return nil
		}
		players = spyRemove(players, me)
		g.Set("players", players)
		st := g.GetString("status")
		if st == "playing" || st == "voting" {
			s := spyReadSecret(g)
			if me == s.Spy {
				spyFinish(g, s, "civ", "spy_left", "", "")
			} else {
				delete(s.Roles, me)
				delete(s.Votes, me)
				if len(players) < spyMinPlayers {
					g.Set("secret", s)
					spyFinish(g, s, "", "few", "", "")
				} else {
					g.Set("secret", s)
					g.Set("voted", spyVotedList(s))
					if st == "voting" {
						spyTryVerdict(g, s, false)
					}
				}
			}
		}
		if g.GetString("host") == me {
			if len(players) == 0 {
				g.Set("host", "")
			} else {
				g.Set("host", players[0])
			}
		}
		return nil
	})

	act("/api/wc/spy/start", func(tx core.App, g *core.Record, me string, b body) error {
		if g.GetString("host") != me {
			return apis.NewForbiddenError("Начать может только тот, кто создал игру", nil)
		}
		if st := g.GetString("status"); st != "lobby" && st != "done" {
			return apis.NewBadRequestError("Раунд уже идёт", nil)
		}
		if len(g.GetStringSlice("players")) < spyMinPlayers {
			return apis.NewBadRequestError("Нужно минимум 3 игрока", nil)
		}
		if b.Minutes >= 3 && b.Minutes <= 20 {
			g.Set("minutes", b.Minutes)
		}
		spyDealRound(g)
		return nil
	})

	// Голос за подозреваемого. Первый голос во время раунда начинает голосование.
	act("/api/wc/spy/vote", func(tx core.App, g *core.Record, me string, b body) error {
		st := g.GetString("status")
		if st != "playing" && st != "voting" {
			return apis.NewBadRequestError("Сейчас нельзя голосовать", nil)
		}
		players := g.GetStringSlice("players")
		if !contains(players, me) {
			return apis.NewForbiddenError("Ты не играешь в этом раунде", nil)
		}
		if b.Target == me || !contains(players, b.Target) {
			return apis.NewBadRequestError("Выбери другого игрока", nil)
		}
		s := spyReadSecret(g)
		s.Votes[me] = b.Target
		g.Set("secret", s)
		g.Set("voted", spyVotedList(s))
		g.Set("status", "voting")
		spyTryVerdict(g, s, false)
		return nil
	})

	// Хозяин досрочно подводит итог голосования (если кто-то не голосует).
	act("/api/wc/spy/tally", func(tx core.App, g *core.Record, me string, b body) error {
		if g.GetString("host") != me {
			return apis.NewForbiddenError("Подвести итог может только хозяин игры", nil)
		}
		if g.GetString("status") != "voting" {
			return apis.NewBadRequestError("Сейчас не голосование", nil)
		}
		spyTryVerdict(g, spyReadSecret(g), true)
		return nil
	})

	// Шпион называет локацию: угадал — победа, нет — проигрыш.
	act("/api/wc/spy/guess", func(tx core.App, g *core.Record, me string, b body) error {
		st := g.GetString("status")
		if st != "playing" && st != "voting" {
			return apis.NewBadRequestError("Раунд уже закончен", nil)
		}
		s := spyReadSecret(g)
		if me != s.Spy {
			return apis.NewForbiddenError("Угадывать локацию может только шпион", nil)
		}
		i := spyLocationIndex(b.Location)
		if i < 0 {
			return apis.NewBadRequestError("Нет такой локации", nil)
		}
		if i == s.Loc {
			spyFinish(g, s, "spy", "guessed", b.Location, "")
		} else {
			spyFinish(g, s, "civ", "wrong_guess", b.Location, "")
		}
		return nil
	})

	// Время вышло — клиенты дёргают это, чтобы не ждать проверку сервера.
	act("/api/wc/spy/tick", func(tx core.App, g *core.Record, me string, b body) error { return nil })

	// Хозяин закрывает игру совсем.
	act("/api/wc/spy/close", func(tx core.App, g *core.Record, me string, b body) error {
		if g.GetString("host") != me {
			return apis.NewForbiddenError("Закрыть может только хозяин игры", nil)
		}
		g.Set("host", "")
		return nil
	})

	// Своя карточка: локация и роль (или «ты шпион»).
	r.GET("/api/wc/spy/card", func(e *core.RequestEvent) error {
		id := e.Request.URL.Query().Get("game")
		g, err := load(e.App, id, e.Auth.Id)
		if err != nil {
			return err
		}
		out := map[string]any{"locations": spyLocationNames(), "status": g.GetString("status"), "round": g.GetInt("round")}
		st := g.GetString("status")
		if st == "lobby" || !contains(g.GetStringSlice("players"), e.Auth.Id) {
			out["playing"] = false
			return e.JSON(http.StatusOK, out)
		}
		s := spyReadSecret(g)
		out["playing"] = true
		out["spy"] = s.Spy == e.Auth.Id
		if s.Spy != e.Auth.Id {
			out["location"] = spyLocations[s.Loc].Name
			out["role"] = s.Roles[e.Auth.Id]
		}
		out["myVote"] = s.Votes[e.Auth.Id]
		return e.JSON(http.StatusOK, out)
	}).Bind(auth)
}

// spyCron: раз в минуту закрываем раунды по времени и чистим брошенные игры.
func spyCron(app core.App) {
	now := time.Now()
	if games, err := app.FindRecordsByFilter("spy_games", "status = 'playing' && ends > 0 && ends <= {:t}", "", 100, 0, dbx.Params{"t": now.UnixMilli()}); err == nil {
		for _, g := range games {
			if spyTimeUp(g) {
				_ = app.Save(g)
			}
		}
	}
	old := now.Add(-6 * time.Hour).UTC().Format(types.DefaultDateLayout)
	if stale, err := app.FindRecordsByFilter("spy_games", "updated < {:t}", "", 100, 0, dbx.Params{"t": old}); err == nil {
		for _, g := range stale {
			_ = app.Delete(g)
		}
	}
}

func spyInfo() map[string]any {
	return map[string]any{"version": 1, "min": spyMinPlayers, "max": spyMaxPlayers}
}
