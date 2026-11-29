package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// Турнир друзей в шахматах на четверых: несколько партий подряд одним составом.
// Хозяин зовёт до трёх друзей, они соглашаются, хозяин начинает — сервер сам создаёт партию
// каждого раунда (цвета меняются, в «2 на 2» каждый играет в паре с каждым), считает таблицу
// и пишет итоги раундов в выбранный чат Winter Chat.

type tournSettings struct {
	Mode    int      `json:"mode"`
	Variant int      `json:"variant"`
	Minutes int      `json:"minutes"`
	Inc     int      `json:"inc"`
	Clock   string   `json:"clock"`
	Rounds  int      `json:"rounds"`
	Bot     int      `json:"bot"`
	Starts  []string `json:"starts"`
}

type tournGame struct {
	ID    string `json:"id"`
	Round int    `json:"round"`
	Done  bool   `json:"done"`
}

func readTournSettings(t *core.Record) tournSettings {
	var s tournSettings
	_ = json.Unmarshal([]byte(t.GetString("settings")), &s)
	return s
}

func readTournGames(t *core.Record) []tournGame {
	var g []tournGame
	_ = json.Unmarshal([]byte(t.GetString("games")), &g)
	return g
}

func readTournTable(t *core.Record) map[string]int {
	m := map[string]int{}
	_ = json.Unmarshal([]byte(t.GetString("table")), &m)
	return m
}

// tournSeat — за какой цвет играет i-й участник в раунде r.
func tournSeat(i, humans, mode, r int) int {
	if mode == 1 && humans == 4 {
		// Пары по очереди: 1+3 против 2+4, 1+2 против 3+4, 1+4 против 2+3.
		sched := [][]int{{0, 1, 2, 3}, {0, 2, 1, 3}, {0, 1, 3, 2}}
		return (sched[r%3][i] + r/3) % 4
	}
	return (i + r) % 4
}

type tournRow struct {
	User   string `json:"user"`
	Name   string `json:"name"`
	Points int    `json:"points"`
}

// tournRows — таблица турнира по очкам.
func tournRows(app core.App, t *core.Record) []tournRow {
	table := readTournTable(t)
	rows := []tournRow{}
	for _, u := range t.GetStringSlice("players") {
		rows = append(rows, tournRow{u, userName(app, u), table[u]})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Points > rows[j].Points })
	return rows
}

func tournJSON(app core.App, t *core.Record) map[string]any {
	set := readTournSettings(t)
	set.Starts = nil
	rows := tournRows(app, t)
	games := readTournGames(t)
	current := ""
	if len(games) > 0 && !games[len(games)-1].Done {
		current = games[len(games)-1].ID
	}
	invited := []map[string]string{}
	for _, u := range t.GetStringSlice("invited") {
		if !contains(t.GetStringSlice("players"), u) {
			invited = append(invited, map[string]string{"user": u, "name": userName(app, u)})
		}
	}
	return map[string]any{
		"id":       t.Id,
		"name":     t.GetString("name"),
		"host":     t.GetString("host"),
		"status":   t.GetString("status"),
		"round":    t.GetInt("round"),
		"settings": set,
		"table":    rows,
		"games":    games,
		"current":  current,
		"invited":  invited,
		"updated":  t.GetDateTime("updated").String(),
	}
}

func tournText(app core.App, t *core.Record, title string) string {
	var b strings.Builder
	b.WriteString(title)
	for i, r := range tournRows(app, t) {
		medal := fmt.Sprintf("%d.", i+1)
		if i < 3 {
			medal = []string{"🥇", "🥈", "🥉"}[i]
		}
		b.WriteString(fmt.Sprintf("\n%s %s — %d", medal, r.Name, r.Points))
	}
	return b.String()
}

// sendToChat — сообщение от user в чат chatID (если он там участник).
func sendToChat(app core.App, user, chatID, text string) {
	if chatID == "" {
		return
	}
	if _, ok := memberOf(app, chatID, user); !ok {
		return
	}
	col, err := app.FindCollectionByNameOrId("messages")
	if err != nil {
		return
	}
	m := core.NewRecord(col)
	m.Set("chat", chatID)
	m.Set("author", user)
	m.Set("text", text)
	_ = app.Save(m)
}

// newRoundGame — партия раунда r: участники сидят по расписанию, остальные места — боты.
func newRoundGame(app core.App, t *core.Record, r int) (*core.Record, error) {
	set := readTournSettings(t)
	humans := t.GetStringSlice("players")
	seats := make([]seat4, 4)
	for i := range seats {
		bot := set.Bot
		if bot < 0 || bot > 3 {
			bot = 1
		}
		seats[i] = seat4{Bot: bot, Name: bot4Names[bot]}
	}
	for i, u := range humans {
		seats[tournSeat(i, len(humans), set.Mode, r)] = seat4{U: u, Name: userName(app, u), Bot: -1}
	}
	start := ""
	if r < len(set.Starts) {
		start = set.Starts[r]
	} else if len(set.Starts) > 0 {
		start = set.Starts[0]
	}
	st := state4{Start: start, Mode: set.Mode, Variant: set.Variant, Moves: []int{}, Out: []int{}, Points: []int{0, 0, 0, 0}, Clock: set.Clock}
	if set.Minutes > 0 {
		ms := int64(set.Minutes) * 60000
		st.Clocks = []int64{ms, ms, ms, ms}
		st.Inc = int64(set.Inc) * 1000
		st.Base = ms
	}
	col, err := app.FindCollectionByNameOrId("games4")
	if err != nil {
		return nil, err
	}
	g := core.NewRecord(col)
	g.Set("host", t.GetString("host"))
	g.Set("players", humans)
	g.Set("seats", seats)
	g.Set("state", st)
	g.Set("seq", 0)
	g.Set("tournament", t.Id)
	g.Set("round", r)
	start4(g, seats)
	if err := app.Save(g); err != nil {
		return nil, err
	}
	games := append(readTournGames(t), tournGame{ID: g.Id, Round: r})
	t.Set("games", games)
	t.Set("round", r)
	return g, nil
}

// tournGameDone — партия турнира закончилась: очки в таблицу, следующий раунд или итог.
func tournGameDone(app core.App, g *core.Record) {
	t, err := app.FindRecordById("tourn4", g.GetString("tournament"))
	if err != nil || t.GetString("status") != "playing" {
		return
	}
	games := readTournGames(t)
	found := false
	for i := range games {
		if games[i].ID == g.Id {
			if games[i].Done {
				return
			}
			games[i].Done = true
			found = true
		}
	}
	if !found {
		return
	}
	t.Set("games", games)
	set := readTournSettings(t)
	seats := readSeats(g)
	st := readState4(g)
	var winners []int
	_ = json.Unmarshal([]byte(g.GetString("winners")), &winners)
	table := readTournTable(t)
	for i, s := range seats {
		if s.U == "" {
			continue
		}
		if set.Mode == 1 {
			switch {
			case len(winners) == 0:
				table[s.U] += 1
			case containsInt(winners, i):
				table[s.U] += 2
			}
		} else {
			place := 1
			for q := 0; q < 4 && q < len(st.Points) && i < len(st.Points); q++ {
				if st.Points[q] > st.Points[i] {
					place++
				}
			}
			table[s.U] += []int{3, 2, 1, 0}[min(place, 4)-1]
		}
	}
	t.Set("table", table)
	r := g.GetInt("round")
	name := t.GetString("name")
	if r+1 < set.Rounds {
		if _, err := newRoundGame(app, t, r+1); err != nil {
			app.Logger().Warn("tourn4 next round", "error", err)
		}
		if app.Save(t) == nil {
			sendToChat(app, t.GetString("host"), t.GetString("chat"), tournText(app, t, fmt.Sprintf("🏟 Турнир «%s»: раунд %d из %d окончен. Начался раунд %d.", name, r+1, set.Rounds, r+2)))
		}
		return
	}
	t.Set("status", "done")
	if app.Save(t) == nil {
		sendToChat(app, t.GetString("host"), t.GetString("chat"), tournText(app, t, fmt.Sprintf("🏆 Турнир «%s» окончен! Итоговая таблица:", name)))
	}
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func registerTourn4Routes(se *core.ServeEvent) {
	r := se.Router
	auth := apis.RequireAuth("users")
	reply := func(e *core.RequestEvent, t *core.Record) error {
		return e.JSON(http.StatusOK, map[string]any{"tourn": tournJSON(e.App, t), "now": nowMs()})
	}

	r.GET("/api/wc/chess4/tourns", func(e *core.RequestEvent) error {
		recs, err := e.App.FindRecordsByFilter("tourn4", "id != ''", "-updated", 30, 0)
		if err != nil {
			return e.InternalServerError("", err)
		}
		items := []map[string]any{}
		for _, t := range recs {
			items = append(items, tournJSON(e.App, t))
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "now": nowMs()})
	}).Bind(auth)

	r.POST("/api/wc/chess4/tourn/create", func(e *core.RequestEvent) error {
		var body struct {
			Name    string   `json:"name"`
			Mode    int      `json:"mode"`
			Variant int      `json:"variant"`
			Minutes int      `json:"minutes"`
			Inc     int      `json:"inc"`
			Clock   string   `json:"clock"`
			Rounds  int      `json:"rounds"`
			Bot     int      `json:"bot"`
			Starts  []string `json:"starts"`
			Invite  []string `json:"invite"`
			Chat    string   `json:"chat"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		if body.Rounds < 1 || body.Rounds > 8 || len(body.Starts) < 1 || body.Mode < 0 || body.Mode > 1 || body.Minutes < 0 || body.Minutes > 60 {
			return e.BadRequestError("Неверные настройки турнира", nil)
		}
		for _, s := range body.Starts {
			if !strings.HasPrefix(s, "WC4POS:") || len(s) > 4000 {
				return e.BadRequestError("Нет начальной позиции", nil)
			}
		}
		me := e.Auth.Id
		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = "Турнир " + userName(e.App, me)
		}
		if len([]rune(name)) > 60 {
			name = string([]rune(name)[:60])
		}
		var invite []string
		for _, u := range body.Invite {
			if u != me && u != "" && !contains(invite, u) && len(invite) < 3 {
				if _, err := e.App.FindRecordById("users", u); err == nil {
					invite = append(invite, u)
				}
			}
		}
		chat := ""
		if _, ok := memberOf(e.App, body.Chat, me); ok {
			chat = body.Chat
		}
		col, err := e.App.FindCollectionByNameOrId("tourn4")
		if err != nil {
			return e.InternalServerError("", err)
		}
		t := core.NewRecord(col)
		t.Set("name", name)
		t.Set("host", me)
		t.Set("players", []string{me})
		t.Set("invited", invite)
		t.Set("status", "open")
		t.Set("settings", tournSettings{body.Mode, body.Variant, body.Minutes, body.Inc, body.Clock, body.Rounds, body.Bot, body.Starts})
		t.Set("games", []tournGame{})
		t.Set("table", map[string]int{})
		t.Set("chat", chat)
		if err := e.App.Save(t); err != nil {
			return e.BadRequestError("Не получилось создать турнир", err)
		}
		mode := "каждый сам за себя"
		if body.Mode == 1 {
			mode = "2 на 2"
		}
		text := fmt.Sprintf("🏟 Зову в турнир «%s» по шахматам на четверых (%s, раундов: %d)! Открой КБЖУ Трекер → Шахматы → Шахматы на четверых → По сети → Турниры.\nWC4TOURN:%s", name, mode, body.Rounds, t.Id)
		for _, u := range invite {
			_ = sendDM(e.App, me, u, text)
		}
		return reply(e, t)
	}).Bind(auth)

	r.POST("/api/wc/chess4/tourn/join", func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			t, err := tx.FindRecordById("tourn4", body.ID)
			if err != nil {
				return apis.NewNotFoundError("Турнир не найден", nil)
			}
			if t.GetString("status") != "open" {
				return apis.NewBadRequestError("Турнир уже начался", nil)
			}
			players := t.GetStringSlice("players")
			if !contains(players, me) {
				inv := t.GetStringSlice("invited")
				if len(inv) > 0 && !contains(inv, me) {
					return apis.NewForbiddenError("Тебя не звали в этот турнир", nil)
				}
				if len(players) >= 4 {
					return apis.NewBadRequestError("В турнире уже 4 участника", nil)
				}
				t.Set("players", append(players, me))
			}
			out = t
			return tx.Save(t)
		})
		if err != nil {
			return err
		}
		return reply(e, out)
	}).Bind(auth)

	r.POST("/api/wc/chess4/tourn/leave", func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		me := e.Auth.Id
		t, err := e.App.FindRecordById("tourn4", body.ID)
		if err != nil {
			return e.NotFoundError("Турнир не найден", nil)
		}
		if t.GetString("status") != "open" {
			return e.BadRequestError("Турнир уже идёт", nil)
		}
		if t.GetString("host") == me {
			if err := e.App.Delete(t); err != nil {
				return e.InternalServerError("", err)
			}
			return e.JSON(http.StatusOK, map[string]any{"deleted": true, "now": nowMs()})
		}
		var players []string
		for _, p := range t.GetStringSlice("players") {
			if p != me {
				players = append(players, p)
			}
		}
		t.Set("players", players)
		if err := e.App.Save(t); err != nil {
			return e.InternalServerError("", err)
		}
		return reply(e, t)
	}).Bind(auth)

	r.POST("/api/wc/chess4/tourn/start", func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.BadRequestError("Не понял запрос", err)
		}
		var out *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			t, err := tx.FindRecordById("tourn4", body.ID)
			if err != nil || t.GetString("host") != e.Auth.Id {
				return apis.NewNotFoundError("Турнир не найден", nil)
			}
			if t.GetString("status") != "open" {
				return apis.NewBadRequestError("Турнир уже начался", nil)
			}
			t.Set("status", "playing")
			table := map[string]int{}
			for _, u := range t.GetStringSlice("players") {
				table[u] = 0
			}
			t.Set("table", table)
			if _, err := newRoundGame(tx, t, 0); err != nil {
				return err
			}
			out = t
			return tx.Save(t)
		})
		if err != nil {
			return err
		}
		set := readTournSettings(out)
		sendToChat(e.App, out.GetString("host"), out.GetString("chat"), fmt.Sprintf("🏟 Начался турнир «%s» по шахматам на четверых: раундов %d. Удачи!", out.GetString("name"), set.Rounds))
		return reply(e, out)
	}).Bind(auth)
}
