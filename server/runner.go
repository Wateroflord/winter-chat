package main

import (
	"net/http"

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
		return e.JSON(http.StatusOK, map[string]any{"best": best})
	}).Bind(apis.RequireAuth("users"))
}
