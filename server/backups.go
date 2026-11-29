package main

import (
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// Личные резервные копии приложений (КБЖУ Трекер и др.) на своём сервере: видит и скачивает только хозяин.
// Хранится по 5 последних копий каждого приложения.

const backupsKeep = 5

func ensureBackupsSchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("user_backups")
	if err != nil {
		col = core.NewBaseCollection("user_backups")
		col.Fields.Add(&core.RelationField{Name: "owner", CollectionId: users.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.TextField{Name: "app", Required: true, Max: 40, Pattern: `^[a-z0-9_-]+$`})
		col.Fields.Add(&core.TextField{Name: "note", Max: 200})
		col.Fields.Add(&core.FileField{Name: "file", MaxSelect: 1, MaxSize: 500 << 20, Required: true, Protected: true})
		col.Fields.Add(&core.NumberField{Name: "size", OnlyInt: true})
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	}
	own := "owner = @request.auth.id"
	col.ListRule = types.Pointer(own)
	col.ViewRule = types.Pointer(own)
	col.CreateRule = types.Pointer(rulesAuthed + " && @request.body.owner = @request.auth.id")
	col.UpdateRule = nil
	col.DeleteRule = types.Pointer(own)
	return app.Save(col)
}

func registerBackupHooks(app core.App) {
	// Старше пятой копии того же приложения — удаляем.
	app.OnRecordAfterCreateSuccess("user_backups").BindFunc(func(e *core.RecordEvent) error {
		r := e.Record
		list, err := e.App.FindRecordsByFilter("user_backups", "owner = {:o} && app = {:a}", "-created", 100, 0,
			dbx.Params{"o": r.GetString("owner"), "a": r.GetString("app")})
		if err == nil {
			for i, old := range list {
				if i >= backupsKeep {
					_ = e.App.Delete(old)
				}
			}
		}
		return e.Next()
	})
}
