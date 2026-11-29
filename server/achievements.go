package main

import (
	"net/http"
	"sort"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Достижения по всем приложениям Winter: сервер сам замечает события (победа в «Шпионе», рекорд
// в раннере, дни Winter Arc, клип из Джарвиса…) и выдаёт значки. Счётчики — в user_stats.

type achievement struct {
	Code  string `json:"code"`
	Emoji string `json:"emoji"`
	Title string `json:"title"`
	Desc  string `json:"desc"`
}

var achievements = []achievement{
	{"spy_win", "🕵️", "Невидимка", "Победить шпионом в «Шпионе»"},
	{"spy_5", "🎭", "Мастер маскировки", "5 побед шпионом"},
	{"spy_catch", "🔎", "Детектив", "Проголосовать за настоящего шпиона"},
	{"draw_guess", "💡", "Угадайка", "Угадать слово в «Рисуй и угадывай»"},
	{"draw_artist", "🎨", "Художник", "10 раз твой рисунок угадали"},
	{"draw_win", "🖌️", "Лучший художник", "Выиграть партию «Рисуй и угадывай»"},
	{"quiz_win", "🧠", "Эрудит", "Выиграть викторину"},
	{"quiz_perfect", "💯", "Всезнайка", "Ответить верно на все вопросы викторины"},
	{"runner_1000", "🏃", "Бегун", "1000 очков в «Зимнем раннере»"},
	{"runner_5000", "❄️", "Снежный марафонец", "5000 очков в «Зимнем раннере»"},
	{"runner_daily", "🏆", "Чемпион дня", "Лучший результат в «Забеге дня»"},
	{"watch_host", "🍿", "Киноман", "Включить «Смотреть вместе»"},
	{"clip_first", "🎬", "Оператор", "Отправить клип из игры"},
	{"night_host", "🎮", "Организатор", "Позвать друзей на игровой вечер"},
	{"chess_win", "♟️", "Шахматист", "Победить друга в шахматы"},
	{"arc_7", "🔥", "Неделя дисциплины", "7 дней в Winter Arc"},
	{"arc_30", "💪", "Месяц дисциплины", "30 дней в Winter Arc"},
	{"arc_100", "👑", "Сто дней", "100 дней в Winter Arc"},
	{"birthday", "🎂", "Именинник", "Отметить день рождения на сервере"},
}

func achievementByCode(code string) *achievement {
	for i := range achievements {
		if achievements[i].Code == code {
			return &achievements[i]
		}
	}
	return nil
}

func ensureAchievementsSchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	ach, err := app.FindCollectionByNameOrId("achievements")
	if err != nil {
		ach = core.NewBaseCollection("achievements")
		ach.Fields.Add(&core.RelationField{Name: "user", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		ach.Fields.Add(&core.TextField{Name: "code", Required: true, Max: 40})
		ach.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		ach.AddIndex("idx_ach_user_code", true, "user, code", "")
	}
	ach.ListRule = types.Pointer(rulesAuthed)
	ach.ViewRule = types.Pointer(rulesAuthed)
	ach.CreateRule, ach.UpdateRule, ach.DeleteRule = nil, nil, nil
	if err := app.Save(ach); err != nil {
		return err
	}
	st, err := app.FindCollectionByNameOrId("user_stats")
	if err != nil {
		st = core.NewBaseCollection("user_stats")
		st.Fields.Add(&core.RelationField{Name: "user", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		st.Fields.Add(&core.TextField{Name: "key", Required: true, Max: 40})
		st.Fields.Add(&core.NumberField{Name: "n", OnlyInt: true})
		st.AddIndex("idx_stats_user_key", true, "user, key", "")
	}
	st.ListRule = types.Pointer("user = @request.auth.id")
	st.ViewRule = types.Pointer("user = @request.auth.id")
	st.CreateRule, st.UpdateRule, st.DeleteRule = nil, nil, nil
	return app.Save(st)
}

// unlock выдаёт достижение (если ещё нет). Ошибки не мешают игре.
func unlock(app core.App, user, code string) {
	if user == "" || achievementByCode(code) == nil {
		return
	}
	if _, err := app.FindFirstRecordByFilter("achievements", "user = {:u} && code = {:c}", dbx.Params{"u": user, "c": code}); err == nil {
		return
	}
	col, err := app.FindCollectionByNameOrId("achievements")
	if err != nil {
		return
	}
	r := core.NewRecord(col)
	r.Set("user", user)
	r.Set("code", code)
	if err := app.Save(r); err != nil {
		app.Logger().Debug("unlock", "error", err)
	}
}

// bump увеличивает счётчик пользователя и возвращает новое значение.
func bump(app core.App, user, key string, by int) int {
	if user == "" {
		return 0
	}
	r, err := app.FindFirstRecordByFilter("user_stats", "user = {:u} && key = {:k}", dbx.Params{"u": user, "k": key})
	if err != nil {
		col, err := app.FindCollectionByNameOrId("user_stats")
		if err != nil {
			return 0
		}
		r = core.NewRecord(col)
		r.Set("user", user)
		r.Set("key", key)
	}
	n := r.GetInt("n") + by
	r.Set("n", n)
	if err := app.Save(r); err != nil {
		return 0
	}
	return n
}

// achievementsAfterSpy — итог раунда «Шпиона».
func achievementsAfterSpy(app core.App, s spySecret, winner string) {
	if winner == "spy" {
		unlock(app, s.Spy, "spy_win")
		if bump(app, s.Spy, "spy_wins", 1) >= 5 {
			unlock(app, s.Spy, "spy_5")
		}
	}
	for voter, target := range s.Votes {
		if target == s.Spy && voter != s.Spy {
			unlock(app, voter, "spy_catch")
		}
	}
}

// arcDays — сколько дней пользователь отметился в Winter Arc.
func arcDays(app core.App, user string) int {
	var res struct {
		N int `db:"n"`
	}
	_ = app.DB().NewQuery("SELECT COUNT(DISTINCT [[day]]) AS n FROM {{arc_scores}} WHERE [[user]] = {:u}").Bind(dbx.Params{"u": user}).One(&res)
	return res.N
}

func registerAchievementHooks(app core.App) {
	// Winter Arc: 7 / 30 / 100 дней.
	app.OnRecordAfterCreateSuccess("arc_scores").BindFunc(func(e *core.RecordEvent) error {
		u := e.Record.GetString("user")
		n := arcDays(e.App, u)
		for _, t := range []struct {
			n    int
			code string
		}{{7, "arc_7"}, {30, "arc_30"}, {100, "arc_100"}} {
			if n >= t.n {
				unlock(e.App, u, t.code)
			}
		}
		return e.Next()
	})
	// Клип из Джарвиса: сообщение с «🎬 Клип».
	app.OnRecordAfterCreateSuccess("messages").BindFunc(func(e *core.RecordEvent) error {
		if strings.Contains(e.Record.GetString("text"), "🎬 Клип") {
			unlock(e.App, e.Record.GetString("author"), "clip_first")
		}
		return e.Next()
	})
	app.OnRecordAfterCreateSuccess("game_nights").BindFunc(func(e *core.RecordEvent) error {
		unlock(e.App, e.Record.GetString("author"), "night_host")
		return e.Next()
	})
	// Шахматы с другом: победитель партии.
	app.OnRecordAfterUpdateSuccess("games").BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("kind") == "chess" && e.Record.GetString("status") == "done" {
			unlock(e.App, e.Record.GetString("winner"), "chess_win")
		}
		return e.Next()
	})
}

func registerAchievementRoutes(se *core.ServeEvent) {
	// Список достижений: определения, мои и сколько у каждого друга.
	se.Router.GET("/api/wc/achievements", func(e *core.RequestEvent) error {
		user := e.Request.URL.Query().Get("user")
		if user == "" {
			user = e.Auth.Id
		}
		mine := []map[string]any{}
		if recs, err := e.App.FindRecordsByFilter("achievements", "user = {:u}", "created", 200, 0, dbx.Params{"u": user}); err == nil {
			for _, r := range recs {
				mine = append(mine, map[string]any{"code": r.GetString("code"), "at": r.GetDateTime("created").String()})
			}
		}
		counts := map[string]int{}
		if all, err := e.App.FindRecordsByFilter("achievements", "id != ''", "", 10000, 0); err == nil {
			for _, r := range all {
				counts[r.GetString("user")]++
			}
		}
		type row struct {
			User string `json:"user"`
			N    int    `json:"n"`
		}
		top := []row{}
		for u, n := range counts {
			top = append(top, row{u, n})
		}
		sort.Slice(top, func(i, j int) bool { return top[i].N > top[j].N || top[i].N == top[j].N && top[i].User < top[j].User })
		return e.JSON(http.StatusOK, map[string]any{"defs": achievements, "mine": mine, "top": top})
	}).Bind(apis.RequireAuth("users"))
}
