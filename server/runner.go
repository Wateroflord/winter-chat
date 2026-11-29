package main

import (
	"net/http"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// «Зимний раннер»: таблица рекордов друзей. Одна запись на игрока, сервер хранит лучший результат.

const runnerMaxScore = 10_000_000

func ensureRunnerSchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("runner_scores")
	if err != nil {
		col = core.NewBaseCollection("runner_scores")
		col.Fields.Add(&core.RelationField{Name: "user", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.NumberField{Name: "best", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "runs", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "flakes", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "meters", OnlyInt: true})
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
		col.AddIndex("idx_runner_user", true, "user", "")
	}
	col.ListRule = types.Pointer(rulesAuthed)
	col.ViewRule = types.Pointer(rulesAuthed)
	col.CreateRule = nil // только через /api/wc/runner/score
	col.UpdateRule = nil
	col.DeleteRule = nil
	return app.Save(col)
}

func registerRunnerRoutes(se *core.ServeEvent) {
	se.Router.POST("/api/wc/runner/score", func(e *core.RequestEvent) error {
		var b struct {
			Score  int `json:"score"`
			Flakes int `json:"flakes"`
			Meters int `json:"meters"`
		}
		if err := e.BindBody(&b); err != nil || b.Score < 0 || b.Score > runnerMaxScore || b.Flakes < 0 || b.Meters < 0 {
			return e.BadRequestError("Непонятный результат", nil)
		}
		me := e.Auth.Id
		var best int
		err := e.App.RunInTransaction(func(tx core.App) error {
			r, err := tx.FindFirstRecordByFilter("runner_scores", "user = {:u}", dbx.Params{"u": me})
			if err != nil {
				col, err := tx.FindCollectionByNameOrId("runner_scores")
				if err != nil {
					return err
				}
				r = core.NewRecord(col)
				r.Set("user", me)
			}
			if b.Score > r.GetInt("best") {
				r.Set("best", b.Score)
			}
			if b.Meters > 0 || b.Flakes > 0 {
				r.Set("runs", r.GetInt("runs")+1)
				r.Set("flakes", r.GetInt("flakes")+b.Flakes)
				r.Set("meters", r.GetInt("meters")+b.Meters)
			}
			best = r.GetInt("best")
			return tx.Save(r)
		})
		if err != nil {
			return err
		}
		if best >= 1000 {
			unlock(e.App, me, "runner_1000")
		}
		if best >= 5000 {
			unlock(e.App, me, "runner_5000")
		}
		return e.JSON(http.StatusOK, map[string]any{"best": best})
	}).Bind(apis.RequireAuth("users"))
}

// ───── «Забег дня»: одна трасса на всех на сутки, лучший результат и «призрак» забега ─────

const runnerGhostMax = 200_000

func ensureRunnerDailySchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("runner_daily")
	if err != nil {
		col = core.NewBaseCollection("runner_daily")
		col.Fields.Add(&core.RelationField{Name: "user", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.TextField{Name: "day", Required: true, Max: 10, Pattern: `^\d{4}-\d{2}-\d{2}$`})
		col.Fields.Add(&core.NumberField{Name: "score", OnlyInt: true})
		col.Fields.Add(&core.NumberField{Name: "tries", OnlyInt: true})
		col.Fields.Add(&core.TextField{Name: "ghost", Max: runnerGhostMax})
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
		col.AddIndex("idx_runner_daily", true, "user, day", "")
	}
	col.ListRule = types.Pointer(rulesAuthed)
	col.ViewRule = types.Pointer(rulesAuthed)
	col.CreateRule, col.UpdateRule, col.DeleteRule = nil, nil, nil
	return app.Save(col)
}

// runnerDayOK: день забега — сегодня или вчера/завтра по UTC (у друзей разные часовые пояса).
func runnerDayOK(day string, now time.Time) bool {
	for _, d := range []int{-1, 0, 1} {
		if now.AddDate(0, 0, d).UTC().Format("2006-01-02") == day {
			return true
		}
	}
	return false
}

func registerRunnerDailyRoutes(se *core.ServeEvent) {
	se.Router.POST("/api/wc/runner/daily", func(e *core.RequestEvent) error {
		var b struct {
			Day   string `json:"day"`
			Score int    `json:"score"`
			Ghost string `json:"ghost"`
		}
		if err := e.BindBody(&b); err != nil || b.Score < 0 || b.Score > runnerMaxScore || !runnerDayOK(b.Day, time.Now()) || len(b.Ghost) > runnerGhostMax {
			return e.BadRequestError("Непонятный результат", nil)
		}
		me := e.Auth.Id
		var best int
		err := e.App.RunInTransaction(func(tx core.App) error {
			r, err := tx.FindFirstRecordByFilter("runner_daily", "user = {:u} && day = {:d}", dbx.Params{"u": me, "d": b.Day})
			if err != nil {
				col, err := tx.FindCollectionByNameOrId("runner_daily")
				if err != nil {
					return err
				}
				r = core.NewRecord(col)
				r.Set("user", me)
				r.Set("day", b.Day)
			}
			r.Set("tries", r.GetInt("tries")+1)
			if b.Score > r.GetInt("score") || r.GetString("ghost") == "" && b.Ghost != "" && b.Score == r.GetInt("score") {
				r.Set("score", b.Score)
				r.Set("ghost", b.Ghost)
			}
			best = r.GetInt("score")
			return tx.Save(r)
		})
		if err != nil {
			return err
		}
		return e.JSON(http.StatusOK, map[string]any{"best": best})
	}).Bind(apis.RequireAuth("users"))
}

// runnerDailyChampion — раз в сутки: лучший во вчерашнем забеге получает «Чемпиона дня».
func runnerDailyChampion(app core.App) {
	day := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	if r, err := app.FindFirstRecordByFilter("runner_daily", "day = {:d} && score > 0", dbx.Params{"d": day}); err == nil {
		list, _ := app.FindRecordsByFilter("runner_daily", "day = {:d}", "-score", 1, 0, dbx.Params{"d": day})
		if len(list) > 0 {
			r = list[0]
		}
		unlock(app, r.GetString("user"), "runner_daily")
	}
}
