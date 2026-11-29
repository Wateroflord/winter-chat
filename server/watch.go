package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

// «Смотреть вместе»: одна комната на чат. Сервер хранит, что играет и с какого места
// (pos секунд в момент at по часам сервера), клиенты сами подстраивают свои плееры.
//
// Источник (src):
//   kind=file    — {"c": "messages"|"cloud_files", "r": id записи, "f": имя файла}
//                  (адрес файла каждый строит сам: у друзей разные адреса сервера — VPN, домашняя сеть);
//   kind=link    — {"url": прямая ссылка на видео/музыку};
//   kind=youtube — {"url": ссылка YouTube, "id": номер видео}.

var watchKinds = []string{"file", "link", "youtube"}

func ensureWatchSchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	chats, err := app.FindCollectionByNameOrId("chats")
	if err != nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("watch_rooms")
	if err != nil {
		col = core.NewBaseCollection("watch_rooms")
		col.Fields.Add(&core.RelationField{Name: "chat", CollectionId: chats.Id, MaxSelect: 1, Required: true, CascadeDelete: true})
		col.Fields.Add(&core.RelationField{Name: "by", CollectionId: users.Id, MaxSelect: 1})
		col.Fields.Add(&core.SelectField{Name: "kind", Values: watchKinds, MaxSelect: 1, Required: true})
		col.Fields.Add(&core.JSONField{Name: "src", MaxSize: 4 << 10})
		col.Fields.Add(&core.TextField{Name: "title", Max: 200})
		col.Fields.Add(&core.BoolField{Name: "playing"})
		col.Fields.Add(&core.NumberField{Name: "pos"})                                           // секунды
		col.Fields.Add(&core.NumberField{Name: "at", OnlyInt: true})                             // мс по часам сервера
		col.Fields.Add(&core.RelationField{Name: "actor", CollectionId: users.Id, MaxSelect: 1}) // кто последний нажал
		col.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
		col.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
		col.AddIndex("idx_watch_chat", true, "chat", "")
	}
	col.ListRule = types.Pointer(ruleMsgMember)
	col.ViewRule = types.Pointer(ruleMsgMember)
	col.CreateRule = nil
	col.UpdateRule = nil
	col.DeleteRule = nil
	return app.Save(col)
}

// watchCheckSrc: источник понятный и (для файлов) из этого чата или из Winter Cloud.
func watchCheckSrc(app core.App, chatID, kind string, src map[string]any) (map[string]any, error) {
	str := func(k string) string { s, _ := src[k].(string); return strings.TrimSpace(s) }
	switch kind {
	case "file":
		c, r, f := str("c"), str("r"), str("f")
		if r == "" || f == "" {
			return nil, apis.NewBadRequestError("Не указан файл", nil)
		}
		rec, err := app.FindRecordById(c, r)
		if err != nil || (c != "messages" && c != "cloud_files") {
			return nil, apis.NewBadRequestError("Файл не найден", nil)
		}
		if c == "messages" && rec.GetString("chat") != chatID {
			return nil, apis.NewForbiddenError("Файл из другого чата", nil)
		}
		field := "files"
		if c == "cloud_files" {
			field = "file"
		}
		if !contains(rec.GetStringSlice(field), f) {
			return nil, apis.NewBadRequestError("Файл не найден", nil)
		}
		return map[string]any{"c": c, "r": r, "f": f}, nil
	case "link", "youtube":
		u := str("url")
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") || len(u) > 2000 {
			return nil, apis.NewBadRequestError("Нужна ссылка, начинающаяся с http", nil)
		}
		out := map[string]any{"url": u}
		if id := str("id"); kind == "youtube" && id != "" {
			out["id"] = id
		}
		return out, nil
	}
	return nil, apis.NewBadRequestError("Непонятный источник", nil)
}

func registerWatchRoutes(se *core.ServeEvent) {
	r := se.Router
	auth := apis.RequireAuth("users")

	// Часы сервера: клиенты считают разницу со своими, чтобы играть синхронно.
	r.GET("/api/wc/time", func(e *core.RequestEvent) error {
		return e.JSON(http.StatusOK, map[string]any{"now": time.Now().UnixMilli()})
	})

	// Включить новое видео, поставить на паузу, перемотать.
	r.POST("/api/wc/watch/set", func(e *core.RequestEvent) error {
		var b struct {
			Chat    string         `json:"chat"`
			Kind    string         `json:"kind"`
			Src     map[string]any `json:"src"`
			Title   string         `json:"title"`
			Playing *bool          `json:"playing"`
			Pos     *float64       `json:"pos"`
		}
		if err := e.BindBody(&b); err != nil || b.Chat == "" {
			return e.BadRequestError("Не указан чат", nil)
		}
		me := e.Auth.Id
		if _, ok := memberOf(e.App, b.Chat, me); !ok {
			return e.ForbiddenError("Ты не участник этого чата", nil)
		}
		changed := false
		var room *core.Record
		err := e.App.RunInTransaction(func(tx core.App) error {
			room, _ = tx.FindFirstRecordByFilter("watch_rooms", "chat = {:c}", dbx.Params{"c": b.Chat})
			if b.Kind != "" {
				src, err := watchCheckSrc(tx, b.Chat, b.Kind, b.Src)
				if err != nil {
					return err
				}
				if room == nil {
					col, err := tx.FindCollectionByNameOrId("watch_rooms")
					if err != nil {
						return err
					}
					room = core.NewRecord(col)
					room.Set("chat", b.Chat)
				}
				old, _ := json.Marshal(room.Get("src"))
				now, _ := json.Marshal(src)
				changed = room.GetString("kind") != b.Kind || string(old) != string(now)
				room.Set("kind", b.Kind)
				room.Set("src", src)
				room.Set("title", cut(strings.TrimSpace(b.Title), 200))
				room.Set("by", me)
				room.Set("pos", 0)
				room.Set("playing", true)
			} else if room == nil {
				return apis.NewBadRequestError("Сначала выбери, что смотреть", nil)
			}
			if b.Pos != nil && *b.Pos >= 0 {
				room.Set("pos", *b.Pos)
			} else if b.Kind == "" && room.GetBool("playing") {
				// Пауза без позиции — считаем, докуда доиграло.
				el := float64(time.Now().UnixMilli()-int64(room.GetInt("at"))) / 1000
				room.Set("pos", room.GetFloat("pos")+el)
			}
			if b.Playing != nil {
				room.Set("playing", *b.Playing)
			}
			room.Set("at", time.Now().UnixMilli())
			room.Set("actor", me)
			return tx.Save(room)
		})
		if err != nil {
			return err
		}
		if changed {
			unlock(e.App, me, "watch_host")
			if msgs, err := e.App.FindCollectionByNameOrId("messages"); err == nil {
				m := core.NewRecord(msgs)
				m.Set("chat", b.Chat)
				m.Set("author", me)
				title := room.GetString("title")
				if title == "" {
					title = "видео"
				}
				m.Set("text", "🎬 Смотрим вместе: «"+title+"». Заходи: меню чата (⋮) → «Смотреть вместе».")
				_ = e.App.Save(m)
			}
		}
		return e.JSON(http.StatusOK, map[string]any{"ok": true, "id": room.Id})
	}).Bind(auth)

	// Выключить совместный просмотр в чате.
	r.POST("/api/wc/watch/stop", func(e *core.RequestEvent) error {
		var b struct {
			Chat string `json:"chat"`
		}
		if err := e.BindBody(&b); err != nil || b.Chat == "" {
			return e.BadRequestError("Не указан чат", nil)
		}
		if _, ok := memberOf(e.App, b.Chat, e.Auth.Id); !ok {
			return e.ForbiddenError("Ты не участник этого чата", nil)
		}
		if room, err := e.App.FindFirstRecordByFilter("watch_rooms", "chat = {:c}", dbx.Params{"c": b.Chat}); err == nil {
			if err := e.App.Delete(room); err != nil {
				return err
			}
		}
		return e.JSON(http.StatusOK, map[string]any{"ok": true})
	}).Bind(auth)
}

// watchCleanup: комнаты, где сутки ничего не происходило, убираем.
func watchCleanup(app core.App) {
	old := time.Now().Add(-24 * time.Hour).UTC().Format(types.DefaultDateLayout)
	if stale, err := app.FindRecordsByFilter("watch_rooms", "updated < {:t}", "", 100, 0, dbx.Params{"t": old}); err == nil {
		for _, r := range stale {
			_ = app.Delete(r)
		}
	}
}
