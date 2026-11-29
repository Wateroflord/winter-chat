package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Шахматы на четверых по сети (из КБЖУ Трекера).
//
// Запись games4 — один стол на 4 места. Место — человек (u), бот (bot 0..3) или свободно.
// Хозяин создаёт стол и зовёт друзей (им приходит сообщение в личку), друзья садятся на свободные места.
// Хозяин может начать раньше — пустые места займут боты. Ходы ботов считают приложения игроков.
//
// Правила ходов проверяют приложения (у всех одна и та же логика), сервер следит за очередью,
// версией партии (seq — два одновременных хода не затрут друг друга) и часами: время считает сервер.
// Когда партия закончилась, сервер пересчитывает рейтинг игроков (таблица chess4_ratings).

type seat4 struct {
	U    string `json:"u"`
	Name string `json:"name"`
	Bot  int    `json:"bot"` // -1 — человек или свободно, 0..3 — уровень бота
}

func (s seat4) free() bool { return s.U == "" && s.Bot < 0 }

type state4 struct {
	Start   string  `json:"start"`
	Mode    int     `json:"mode"` // 0 — каждый сам за себя, 1 — 2 на 2
	Variant int     `json:"variant"`
	Moves   []int   `json:"moves"`
	Turn    int     `json:"turn"`
	Clocks  []int64 `json:"clocks,omitempty"` // сколько мс осталось у каждого на момент turnAt
	Inc     int64   `json:"inc"`
	TurnAt  int64   `json:"turnAt"`
	Clock   string  `json:"clock"`
	Base    int64   `json:"base,omitempty"` // время на партию, мс
	Out     []int   `json:"out"`
	Points  []int   `json:"points"`
}

// Рейтинги ботов (как в приложении).
var bot4Ratings = []int{800, 1200, 1600, 2000}
var bot4Names = []string{"Бот: лёгкий", "Бот: средний", "Бот: сильный", "Бот: мастер"}

func ensureChess4Schema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("games4")
	if err != nil {
		col = core.NewBaseCollection("games4")
		col.Fields.Add(&core.RelationField{Name: "host", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "players", CollectionId: users.Id, MaxSelect: 4})
		col.Fields.Add(&core.RelationField{Name: "invited", CollectionId: users.Id, MaxSelect: 50})
		col.Fields.Add(&core.SelectField{Name: "status", Values: []string{"open", "playing", "done"}, MaxSelect: 1, Required: true})
		col.Fields.Add(&core.JSONField{Name: "seats", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "state", MaxSize: 128 << 10})
		col.Fields.Add(&core.NumberField{Name: "seq", OnlyInt: true})
		col.Fields.Add(&core.TextField{Name: "result", Max: 300})
		col.Fields.Add(&core.JSONField{Name: "winners", MaxSize: 1 << 10})
		col.Fields.Add(&core.BoolField{Name: "rated"})
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
		col.AddIndex("idx_games4_status", false, "status", "")
	}
	// Чат за столом, реванш, турнир.
	addField(col, &core.JSONField{Name: "chat", MaxSize: 32 << 10})
	addField(col, &core.TextField{Name: "rematch", Max: 30})
	addField(col, &core.TextField{Name: "tournament", Max: 30})
	addField(col, &core.NumberField{Name: "round", OnlyInt: true})
	// Всё меняется только через /api/wc/chess4/… — там же проверки.
	// Идущие партии видят все (можно смотреть, как играют друзья).
	see := "players.id ?= @request.auth.id || (@request.auth.id != '' && (status = 'playing' || (status = 'open' && (invited:length = 0 || invited.id ?= @request.auth.id))))"
	col.ListRule = types.Pointer(see)
	col.ViewRule = types.Pointer(see)
	col.CreateRule = nil
	col.UpdateRule = nil
	col.DeleteRule = nil
	if err := app.Save(col); err != nil {
		return err
	}

	rt, err := app.FindCollectionByNameOrId("chess4_ratings")
	if err != nil {
		rt = core.NewBaseCollection("chess4_ratings")
		rt.Fields.Add(&core.RelationField{Name: "user", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		rt.Fields.Add(&core.NumberField{Name: "rating", OnlyInt: true})
		rt.Fields.Add(&core.NumberField{Name: "best", OnlyInt: true})
		rt.Fields.Add(&core.NumberField{Name: "played", OnlyInt: true})
		rt.Fields.Add(&core.NumberField{Name: "wins", OnlyInt: true})
		rt.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
		rt.AddIndex("idx_chess4_ratings_user", true, "user", "")
	}
	rt.ListRule = types.Pointer(rulesAuthed)
	rt.ViewRule = types.Pointer(rulesAuthed)
	rt.CreateRule = nil
	rt.UpdateRule = nil
	rt.DeleteRule = nil
	if err := app.Save(rt); err != nil {
		return err
	}

	// Турниры друзей: несколько партий подряд одним составом, общая таблица.
	tr, err := app.FindCollectionByNameOrId("tourn4")
	if err != nil {
		tr = core.NewBaseCollection("tourn4")
		tr.Fields.Add(&core.TextField{Name: "name", Max: 60})
		tr.Fields.Add(&core.RelationField{Name: "host", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		tr.Fields.Add(&core.RelationField{Name: "players", CollectionId: users.Id, MaxSelect: 4})
		tr.Fields.Add(&core.RelationField{Name: "invited", CollectionId: users.Id, MaxSelect: 50})
		tr.Fields.Add(&core.SelectField{Name: "status", Values: []string{"open", "playing", "done"}, MaxSelect: 1, Required: true})
		tr.Fields.Add(&core.JSONField{Name: "settings", MaxSize: 64 << 10})
		tr.Fields.Add(&core.JSONField{Name: "games", MaxSize: 4 << 10})
		tr.Fields.Add(&core.JSONField{Name: "table", MaxSize: 4 << 10})
		tr.Fields.Add(&core.NumberField{Name: "round", OnlyInt: true})
		tr.Fields.Add(&core.TextField{Name: "chat", Max: 30})
		tr.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		tr.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	}
	tr.ListRule = types.Pointer(rulesAuthed)
	tr.ViewRule = types.Pointer(rulesAuthed)
	tr.CreateRule = nil
	tr.UpdateRule = nil
	tr.DeleteRule = nil
	return app.Save(tr)
}

// ---------- кто сейчас смотрит партию (чтобы не слать «твой ход» тому, кто и так за доской) ----------

var watch4 = struct {
	sync.Mutex
	m map[string]map[string]time.Time
}{m: map[string]map[string]time.Time{}}

func seen4(game, user string) {
	watch4.Lock()
	defer watch4.Unlock()
	w := watch4.m[game]
	if w == nil {
		w = map[string]time.Time{}
		watch4.m[game] = w
	}
	w[user] = time.Now()
	if len(watch4.m) > 500 {
		for k, v := range watch4.m {
			fresh := false
			for _, t := range v {
				if time.Since(t) < time.Minute {
					fresh = true
				}
			}
			if !fresh {
				delete(watch4.m, k)
			}
		}
	}
}

func watching4(game string) []string {
	watch4.Lock()
	defer watch4.Unlock()
	out := []string{}
	for u, t := range watch4.m[game] {
		if time.Since(t) < 8*time.Second {
			out = append(out, u)
		}
	}
	return out
}

type chat4 struct {
	U    string `json:"u"`
	Name string `json:"name"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

func readChat4(r *core.Record) []chat4 {
	var c []chat4
	_ = json.Unmarshal([]byte(r.GetString("chat")), &c)
	if c == nil {
		c = []chat4{}
	}
	return c
}

func nowMs() int64 { return time.Now().UnixMilli() }

func readSeats(r *core.Record) []seat4 {
	var s []seat4
	_ = json.Unmarshal([]byte(r.GetString("seats")), &s)
	for len(s) < 4 {
		s = append(s, seat4{Bot: -1})
	}
	return s[:4]
}

func readState4(r *core.Record) state4 {
	var st state4
	_ = json.Unmarshal([]byte(r.GetString("state")), &st)
	if st.Moves == nil {
		st.Moves = []int{}
	}
	if st.Out == nil {
		st.Out = []int{}
	}
	if len(st.Points) < 4 {
		st.Points = []int{0, 0, 0, 0}
	}
	return st
}

func userName(app core.App, id string) string {
	u, err := app.FindRecordById("users", id)
	if err != nil {
		return "Друг"
	}
	return firstNonEmpty(u.GetString("name"), u.GetString("username"))
}

func game4JSON(r *core.Record) map[string]any {
	var winners []int
	_ = json.Unmarshal([]byte(r.GetString("winners")), &winners)
	if winners == nil {
		winners = []int{}
	}
	return map[string]any{
		"id":         r.Id,
		"host":       r.GetString("host"),
		"status":     r.GetString("status"),
		"seats":      readSeats(r),
		"state":      readState4(r),
		"seq":        r.GetInt("seq"),
		"result":     r.GetString("result"),
		"winners":    winners,
		"updated":    r.GetDateTime("updated").String(),
		"invited":    r.GetStringSlice("invited"),
		"chat":       readChat4(r),
		"rematch":    r.GetString("rematch"),
		"tournament": r.GetString("tournament"),
		"round":      r.GetInt("round"),
		"watching":   watching4(r.Id),
	}
}

func canSee4(r *core.Record, me string) bool {
	if contains(r.GetStringSlice("players"), me) {
		return true
	}
	if r.GetString("status") == "playing" || r.GetString("tournament") != "" {
		return true // зрители
	}
	inv := r.GetStringSlice("invited")
	return r.GetString("status") == "open" && (len(inv) == 0 || contains(inv, me))
}

// start4: партия началась — часы пошли.
func start4(r *core.Record, seats []seat4) {
	for i := range seats {
		if seats[i].free() {
			seats[i].Bot = 1
			seats[i].Name = bot4Names[1]
		}
	}
	st := readState4(r)
	st.TurnAt = nowMs()
	r.Set("seats", seats)
	r.Set("state", st)
	r.Set("status", "playing")
}

func variant4Name(v int) string {
	switch v {
	case 1:
		return " · Царь горы"
	case 2:
		return " · Шахматы 960"
	}
	return ""
}

// sendDM — сообщение от from к to в их личный чат (чат создаётся, если его ещё нет).
func sendDM(app core.App, from, to, text string) error {
	var chat *core.Record
	cands, err := app.FindRecordsByFilter("chats", "is_group = false", "", 0, 0)
	if err != nil {
		return err
	}
	for _, c := range cands {
		m := c.GetStringSlice("members")
		if len(m) == 2 && contains(m, from) && contains(m, to) && c.GetString("parent") == "" {
			chat = c
			break
		}
	}
	if chat == nil {
		col, err := app.FindCollectionByNameOrId("chats")
		if err != nil {
			return err
		}
		chat = core.NewRecord(col)
		chat.Set("members", []string{from, to})
		chat.Set("owner", from)
		chat.Set("is_group", false)
		if err := app.Save(chat); err != nil {
			return err
		}
	}
	col, err := app.FindCollectionByNameOrId("messages")
	if err != nil {
		return err
	}
	m := core.NewRecord(col)
	m.Set("chat", chat.Id)
	m.Set("author", from)
	m.Set("text", text)
	return app.Save(m)
}

// ---------- рейтинг ----------

func expected4(me, other float64) float64 { return 1 / (1 + math.Pow(10, (other-me)/400)) }

// newRatings4 — как newRating в приложении, для каждого человека за столом.
func newRatings4(mode int, ratings []int, winners []int, points []int, humans []int) map[int]int {
	won := func(p int) bool {
		for _, w := range winners {
			if w == p {
				return true
			}
		}
		return false
	}
	out := map[int]int{}
	for _, me := range humans {
		r := float64(ratings[me])
		delta := 0.0
		if mode == 1 {
			var mine, theirs float64
			for p := 0; p < 4; p++ {
				if p%2 == me%2 {
					mine += float64(ratings[p]) / 2
				} else {
					theirs += float64(ratings[p]) / 2
				}
			}
			s := 0.0
			if len(winners) == 0 {
				s = 0.5
			} else if won(me) {
				s = 1
			}
			delta = 32 * (s - expected4(mine, theirs))
		} else {
			for q := 0; q < 4; q++ {
				if q == me {
					continue
				}
				s := 0.0
				if points[me] > points[q] {
					s = 1
				} else if points[me] == points[q] {
					s = 0.5
				}
				delta += 16 * (s - expected4(r, float64(ratings[q])))
			}
		}
		out[me] = int(math.Max(100, math.Round(r+delta)))
	}
	return out
}

func ratingRecord(app core.App, user string) (*core.Record, error) {
	if r, err := app.FindFirstRecordByFilter("chess4_ratings", "user = {:u}", dbx.Params{"u": user}); err == nil {
		return r, nil
	}
	col, err := app.FindCollectionByNameOrId("chess4_ratings")
	if err != nil {
		return nil, err
	}
	r := core.NewRecord(col)
	r.Set("user", user)
	r.Set("rating", 1200)
	r.Set("best", 1200)
	return r, nil
}

// rate4: в рейтинг идут партии, где за столом хотя бы два человека.
func rate4(app core.App, g *core.Record) {
	if g.GetBool("rated") || g.GetString("status") != "done" {
		return
	}
	seats := readSeats(g)
	st := readState4(g)
	var winners []int
	_ = json.Unmarshal([]byte(g.GetString("winners")), &winners)
	ratings := make([]int, 4)
	recs := map[int]*core.Record{}
	var humans []int
	for i, s := range seats {
		if s.U != "" {
			rec, err := ratingRecord(app, s.U)
			if err != nil {
				return
			}
			recs[i] = rec
			ratings[i] = rec.GetInt("rating")
			humans = append(humans, i)
		} else if s.Bot >= 0 && s.Bot < len(bot4Ratings) {
			ratings[i] = bot4Ratings[s.Bot]
		} else {
			ratings[i] = 1200
		}
	}
	g.Set("rated", true)
	if len(humans) < 2 || len(st.Moves) < 8 {
		return
	}
	nr := newRatings4(st.Mode, ratings, winners, st.Points, humans)
	for _, i := range humans {
		rec := recs[i]
		rec.Set("rating", nr[i])
		if nr[i] > rec.GetInt("best") {
			rec.Set("best", nr[i])
		}
		rec.Set("played", rec.GetInt("played")+1)
		for _, w := range winners {
			if w == i && (st.Mode == 1 || len(winners) == 1) {
				rec.Set("wins", rec.GetInt("wins")+1)
			}
		}
		if err := app.Save(rec); err != nil {
			app.Logger().Warn("chess4 rating", "error", err)
		}
	}
}

// ---------- маршруты ----------

func registerChess4Routes(se *core.ServeEvent) {
	r := se.Router
	auth := apis.RequireAuth("users")

	reply := func(e *core.RequestEvent, g *core.Record) error {
		return e.JSON(http.StatusOK, map[string]any{"game": game4JSON(g), "now": nowMs()})
	}

	r.GET("/api/wc/now", func(e *core.RequestEvent) error {
		return e.JSON(http.StatusOK, map[string]any{"now": nowMs()})
	})

	// Мои столы, открытые приглашения и последние сыгранные.
	r.GET("/api/wc/chess4/list", func(e *core.RequestEvent) error {
		me := e.Auth.Id
		items := []map[string]any{}
		recs, err := e.App.FindRecordsByFilter("games4", "status = 'open' || status = 'playing' || players.id ?= {:me}", "-updated", 100, 0, dbx.Params{"me": me})
		if err != nil {
			return e.InternalServerError("", err)
		}
		done := 0
		for _, g := range recs {
			if !canSee4(g, me) {
				continue
			}
			if g.GetString("status") == "done" {
				if done >= 15 {
					continue
				}
				done++
			}
			items = append(items, game4JSON(g))
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "now": nowMs()})
	}).Bind(auth)

	r.GET("/api/wc/chess4/game/{id}", func(e *core.RequestEvent) error {
		g, err := e.App.FindRecordById("games4", e.Request.PathValue("id"))
		if err != nil || !canSee4(g, e.Auth.Id) {
			return e.NotFoundError("Партия не найдена", nil)
		}
		if e.Request.URL.Query().Get("peek") == "" {
			seen4(g.Id, e.Auth.Id)
		}
		return reply(e, g)
	}).Bind(auth)

	// Сообщение или эмодзи за столом (игроки и зрители).
	r.POST("/api/wc/chess4/say", func(e *core.RequestEvent) error {
		var body struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		text := strings.TrimSpace(body.Text)
		if text == "" {
			return e.BadRequestError("Пустое сообщение", nil)
		}
		if len([]rune(text)) > 200 {
			text = string([]rune(text)[:200])
		}
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			g, err := tx.FindRecordById("games4", body.ID)
			if err != nil || !canSee4(g, e.Auth.Id) {
				return apis.NewNotFoundError("Партия не найдена", nil)
			}
			c := append(readChat4(g), chat4{U: e.Auth.Id, Name: userName(tx, e.Auth.Id), Text: text, At: nowMs()})
			if len(c) > 60 {
				c = c[len(c)-60:]
			}
			g.Set("chat", c)
			out = g
			return tx.Save(g)
		})
		if err != nil {
			return err
		}
		seen4(out.Id, e.Auth.Id)
		return reply(e, out)
	}).Bind(auth)

	// Реванш: новый стол тем же составом. Остальных зовём в личку, они садятся на свои места.
	r.POST("/api/wc/chess4/rematch", func(e *core.RequestEvent) error {
		var body struct {
			ID    string `json:"id"`
			Start string `json:"start"`
		}
		if err := e.BindBody(&body); err != nil || !strings.HasPrefix(body.Start, "WC4POS:") {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		var out *core.Record
		var invite []string
		err := e.App.RunInTransaction(func(tx core.App) error {
			old, err := tx.FindRecordById("games4", body.ID)
			if err != nil || !contains(old.GetStringSlice("players"), me) {
				return apis.NewNotFoundError("Партия не найдена", nil)
			}
			if old.GetString("status") != "done" {
				return apis.NewBadRequestError("Партия ещё идёт", nil)
			}
			if id := old.GetString("rematch"); id != "" {
				if g, err := tx.FindRecordById("games4", id); err == nil {
					out = g
					return nil
				}
			}
			seats := readSeats(old)
			st := readState4(old)
			for i, s := range seats {
				if s.U != "" && s.U != me {
					invite = append(invite, s.U)
					seats[i] = seat4{Bot: -1}
				}
			}
			ns := state4{Start: body.Start, Mode: st.Mode, Variant: st.Variant, Moves: []int{}, Out: []int{}, Points: []int{0, 0, 0, 0}, Clock: st.Clock, Inc: st.Inc, Base: st.Base}
			if len(st.Clocks) == 4 {
				ms := st.Base
				if ms <= 0 && st.Clock != "" {
					// исходное время: в часах ничего не храним, кроме прибавки — берём из названия «N мин»
					var n int
					fmt.Sscanf(st.Clock, "%d", &n)
					ms = int64(n) * 60000
				}
				if ms <= 0 {
					ms = 5 * 60000
				}
				ns.Clocks = []int64{ms, ms, ms, ms}
			}
			col, err := tx.FindCollectionByNameOrId("games4")
			if err != nil {
				return err
			}
			g := core.NewRecord(col)
			g.Set("host", me)
			g.Set("players", []string{me})
			g.Set("invited", invite)
			g.Set("seats", seats)
			g.Set("state", ns)
			g.Set("status", "open")
			g.Set("seq", 0)
			free := 0
			for _, s := range seats {
				if s.free() {
					free++
				}
			}
			if free == 0 {
				start4(g, seats)
			}
			if err := tx.Save(g); err != nil {
				return err
			}
			old.Set("rematch", g.Id)
			if err := tx.Save(old); err != nil {
				return err
			}
			out = g
			return nil
		})
		if err != nil {
			return err
		}
		for _, u := range invite {
			_ = sendDM(e.App, me, u, fmt.Sprintf("♟ Реванш в шахматах на четверых! Садись за стол: КБЖУ Трекер → Шахматы → Шахматы на четверых → По сети.\nWC4GAME:%s", out.Id))
		}
		return reply(e, out)
	}).Bind(auth)

	r.POST("/api/wc/chess4/create", func(e *core.RequestEvent) error {
		var body struct {
			Mode    int      `json:"mode"`
			Variant int      `json:"variant"`
			Start   string   `json:"start"`
			Seat    int      `json:"seat"`
			Bots    []int    `json:"bots"`
			Minutes int      `json:"minutes"`
			Inc     int      `json:"inc"`
			Clock   string   `json:"clock"`
			Invite  []string `json:"invite"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		if !strings.HasPrefix(body.Start, "WC4POS:") || len(body.Start) > 4000 {
			return e.BadRequestError("Нет начальной позиции", nil)
		}
		if body.Seat < 0 || body.Seat > 3 || body.Mode < 0 || body.Mode > 1 || body.Minutes < 0 || body.Minutes > 60 || body.Inc < 0 || body.Inc > 60 {
			return e.BadRequestError("Неверные настройки", nil)
		}
		me := e.Auth.Id
		seats := make([]seat4, 4)
		for i := range seats {
			seats[i] = seat4{Bot: -1}
			if i < len(body.Bots) && body.Bots[i] >= 0 && body.Bots[i] < len(bot4Names) {
				seats[i] = seat4{Bot: body.Bots[i], Name: bot4Names[body.Bots[i]]}
			}
		}
		seats[body.Seat] = seat4{U: me, Name: userName(e.App, me), Bot: -1}
		st := state4{Start: body.Start, Mode: body.Mode, Variant: body.Variant, Moves: []int{}, Out: []int{}, Points: []int{0, 0, 0, 0}, Clock: body.Clock}
		if body.Minutes > 0 {
			ms := int64(body.Minutes) * 60000
			st.Clocks = []int64{ms, ms, ms, ms}
			st.Inc = int64(body.Inc) * 1000
			st.Base = ms
		}
		var invite []string
		for _, u := range body.Invite {
			if u != me && u != "" && !contains(invite, u) {
				if _, err := e.App.FindRecordById("users", u); err == nil {
					invite = append(invite, u)
				}
			}
		}
		col, err := e.App.FindCollectionByNameOrId("games4")
		if err != nil {
			return e.InternalServerError("", err)
		}
		g := core.NewRecord(col)
		g.Set("host", me)
		g.Set("players", []string{me})
		g.Set("invited", invite)
		g.Set("seats", seats)
		g.Set("state", st)
		g.Set("status", "open")
		g.Set("seq", 0)
		free := 0
		for _, s := range seats {
			if s.free() {
				free++
			}
		}
		if free == 0 {
			start4(g, seats)
		}
		if err := e.App.Save(g); err != nil {
			return e.BadRequestError("Не получилось создать стол", err)
		}
		if free > 0 {
			mode := "каждый сам за себя"
			if body.Mode == 1 {
				mode = "2 на 2"
			}
			clock := ""
			if body.Clock != "" && body.Minutes > 0 {
				clock = " · " + body.Clock
			}
			text := fmt.Sprintf("♟ Зову в шахматы на четверых (%s%s%s)! Открой КБЖУ Трекер → Шахматы → Шахматы на четверых → По сети.\nWC4GAME:%s", mode, variant4Name(body.Variant), clock, g.Id)
			for _, u := range invite {
				if err := sendDM(e.App, me, u, text); err != nil {
					e.App.Logger().Warn("chess4 invite", "error", err)
				}
			}
		}
		return reply(e, g)
	}).Bind(auth)

	r.POST("/api/wc/chess4/join", func(e *core.RequestEvent) error {
		var body struct {
			ID   string `json:"id"`
			Seat int    `json:"seat"`
		}
		if err := e.BindBody(&body); err != nil || body.Seat < 0 || body.Seat > 3 {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			g, err := tx.FindRecordById("games4", body.ID)
			if err != nil || !canSee4(g, me) {
				return apis.NewNotFoundError("Стол не найден", nil)
			}
			if g.GetString("status") != "open" {
				return apis.NewBadRequestError("Партия уже началась", nil)
			}
			seats := readSeats(g)
			for i, s := range seats {
				if s.U == me {
					// Пересесть на другое место.
					if seats[body.Seat].free() {
						seats[i] = seat4{Bot: -1}
					} else {
						return apis.NewBadRequestError("Это место занято", nil)
					}
				}
			}
			if !seats[body.Seat].free() {
				return apis.NewBadRequestError("Это место занято", nil)
			}
			seats[body.Seat] = seat4{U: me, Name: userName(tx, me), Bot: -1}
			players := g.GetStringSlice("players")
			if !contains(players, me) {
				players = append(players, me)
			}
			g.Set("players", players)
			g.Set("seats", seats)
			free := 0
			for _, s := range seats {
				if s.free() {
					free++
				}
			}
			if free == 0 {
				start4(g, seats)
			}
			g.Set("seq", g.GetInt("seq")+1)
			out = g
			return tx.Save(g)
		})
		if err != nil {
			return err
		}
		return reply(e, out)
	}).Bind(auth)

	// Хозяин начинает партию: пустые места займут боты.
	r.POST("/api/wc/chess4/start", func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			g, err := tx.FindRecordById("games4", body.ID)
			if err != nil || g.GetString("host") != e.Auth.Id {
				return apis.NewNotFoundError("Стол не найден", nil)
			}
			if g.GetString("status") != "open" {
				return apis.NewBadRequestError("Партия уже началась", nil)
			}
			start4(g, readSeats(g))
			g.Set("seq", g.GetInt("seq")+1)
			out = g
			return tx.Save(g)
		})
		if err != nil {
			return err
		}
		return reply(e, out)
	}).Bind(auth)

	// Встать из-за стола (пока партия не началась). Хозяин — убирает стол.
	r.POST("/api/wc/chess4/leave", func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		g, err := e.App.FindRecordById("games4", body.ID)
		if err != nil || !canSee4(g, me) {
			return e.NotFoundError("Стол не найден", nil)
		}
		status := g.GetString("status")
		if g.GetString("host") == me && status != "playing" {
			if err := e.App.Delete(g); err != nil {
				return e.InternalServerError("", err)
			}
			return e.JSON(http.StatusOK, map[string]any{"deleted": true, "now": nowMs()})
		}
		if status != "open" {
			return e.BadRequestError("Партия идёт — чтобы выйти, сдайся", nil)
		}
		seats := readSeats(g)
		for i, s := range seats {
			if s.U == me {
				seats[i] = seat4{Bot: -1}
			}
		}
		var players []string
		for _, p := range g.GetStringSlice("players") {
			if p != me {
				players = append(players, p)
			}
		}
		g.Set("seats", seats)
		g.Set("players", players)
		g.Set("seq", g.GetInt("seq")+1)
		if err := e.App.Save(g); err != nil {
			return e.InternalServerError("", err)
		}
		return reply(e, g)
	}).Bind(auth)

	// Ход. move < 0 — выбывание: −(p+1) сдался, −(p+11) кончилось время.
	r.POST("/api/wc/chess4/move", func(e *core.RequestEvent) error {
		var body struct {
			ID      string `json:"id"`
			Seq     int    `json:"seq"`
			Move    int    `json:"move"`
			Next    int    `json:"next"`
			Out     []int  `json:"out"`
			Points  []int  `json:"points"`
			Over    bool   `json:"over"`
			Result  string `json:"result"`
			Winners []int  `json:"winners"`
		}
		if err := e.BindBody(&body); err != nil || body.Next < 0 || body.Next > 3 {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			g, err := tx.FindRecordById("games4", body.ID)
			if err != nil || !contains(g.GetStringSlice("players"), me) {
				return apis.NewNotFoundError("Партия не найдена", nil)
			}
			if g.GetString("status") != "playing" {
				return apis.NewBadRequestError("Партия не идёт", nil)
			}
			if body.Seq != g.GetInt("seq") {
				return apis.NewBadRequestError("Партия изменилась — обнови", nil)
			}
			seats := readSeats(g)
			st := readState4(g)
			mover := st.Turn
			now := nowMs()
			left := int64(math.MaxInt64)
			if len(st.Clocks) == 4 {
				left = st.Clocks[mover] - (now - st.TurnAt)
			}
			if body.Move < 0 {
				p := (-body.Move - 1) % 10
				timeout := -body.Move > 10
				if p < 0 || p > 3 {
					return apis.NewBadRequestError("Неверный ход", nil)
				}
				if timeout {
					// Флаг: у того, кто ходит, правда кончилось время (с запасом на связь).
					if p != mover || left > 1500 {
						return apis.NewBadRequestError("Время ещё не вышло", nil)
					}
				} else if seats[p].U != me {
					return apis.NewForbiddenError("Сдаться можно только за себя", nil)
				}
				if p == mover && len(st.Clocks) == 4 {
					st.Clocks[mover] = max(0, left)
				}
			} else {
				s := seats[mover]
				if s.U != me && s.Bot < 0 {
					return apis.NewForbiddenError("Сейчас не твой ход", nil)
				}
				if len(st.Clocks) == 4 {
					if left < -3000 {
						return apis.NewBadRequestError("Время вышло", nil)
					}
					st.Clocks[mover] = max(0, left) + st.Inc
				}
			}
			st.Moves = append(st.Moves, body.Move)
			if body.Next != st.Turn || body.Move >= 0 {
				st.TurnAt = now
			}
			st.Turn = body.Next
			if body.Out != nil {
				st.Out = body.Out
			}
			if len(body.Points) == 4 {
				st.Points = body.Points
			}
			g.Set("state", st)
			g.Set("seq", g.GetInt("seq")+1)
			if body.Over {
				g.Set("status", "done")
				res := body.Result
				if len([]rune(res)) > 290 {
					res = string([]rune(res)[:290])
				}
				g.Set("result", res)
				w := body.Winners
				if w == nil {
					w = []int{}
				}
				g.Set("winners", w)
				rate4(tx, g)
			}
			out = g
			return tx.Save(g)
		})
		if err != nil {
			return err
		}
		if out.GetString("status") == "done" && out.GetString("tournament") != "" {
			tournGameDone(e.App, out)
		}
		return reply(e, out)
	}).Bind(auth)

	registerTourn4Routes(se)

	// Рейтинг друзей.
	r.GET("/api/wc/chess4/top", func(e *core.RequestEvent) error {
		recs, err := e.App.FindRecordsByFilter("chess4_ratings", "played > 0", "-rating", 100, 0)
		if err != nil {
			return e.InternalServerError("", err)
		}
		items := []map[string]any{}
		for _, r := range recs {
			items = append(items, map[string]any{
				"user":   r.GetString("user"),
				"name":   userName(e.App, r.GetString("user")),
				"rating": r.GetInt("rating"),
				"best":   r.GetInt("best"),
				"played": r.GetInt("played"),
				"wins":   r.GetInt("wins"),
			})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i]["rating"].(int) > items[j]["rating"].(int) })
		return e.JSON(http.StatusOK, map[string]any{"items": items, "now": nowMs()})
	}).Bind(auth)
}

// cleanupChess4: пустые столы старше суток убираем, брошенные партии (3 дня без ходов) закрываем.
func cleanupChess4(app core.App) {
	now := time.Now().UTC()
	dayAgo := now.Add(-24 * time.Hour).Format(types.DefaultDateLayout)
	if old, err := app.FindRecordsByFilter("games4", "status = 'open' && updated < {:t}", "", 200, 0, dbx.Params{"t": dayAgo}); err == nil {
		for _, r := range old {
			_ = app.Delete(r)
		}
	}
	ago := now.Add(-72 * time.Hour).Format(types.DefaultDateLayout)
	if stale, err := app.FindRecordsByFilter("games4", "status = 'playing' && updated < {:t}", "", 200, 0, dbx.Params{"t": ago}); err == nil {
		for _, r := range stale {
			r.Set("status", "done")
			r.Set("result", "Партия брошена")
			r.Set("rated", true)
			if app.Save(r) == nil && r.GetString("tournament") != "" {
				tournGameDone(app, r)
			}
		}
	}
}

func chess4Info() map[string]any { return map[string]any{"version": 1} }
