package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// Общая группа «📢 Winter Hub» для всех на сервере: новости хаба (новые версии приложений) и дни рождения.
// Сообщения в ней — от сервера (без автора), приложение подписывает их «❄ Winter Hub».
// Дни рождения: каждый указывает свой в профиле (ММ-ДД), в этот день сервер поздравляет в группе.

const (
	announceName   = "📢 Winter Hub"
	announceMarker = "winter-hub-news"
	catalogURL     = "https://raw.githubusercontent.com/Wateroflord/winter-hub/main/catalog.json"
)

type announceState struct {
	Seeded    bool              `json:"seeded"`
	Posted    map[string]bool   `json:"posted"`    // хэши новостей, уже отправленных в группу
	Birthdays map[string]string `json:"birthdays"` // user → год, когда уже поздравили
}

func announceStatePath(app core.App) string {
	return filepath.Join(app.DataDir(), "announce_state.json")
}

func loadAnnounceState(app core.App) announceState {
	s := announceState{Posted: map[string]bool{}, Birthdays: map[string]string{}}
	if b, err := os.ReadFile(announceStatePath(app)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Posted == nil {
		s.Posted = map[string]bool{}
	}
	if s.Birthdays == nil {
		s.Birthdays = map[string]string{}
	}
	return s
}

func saveAnnounceState(app core.App, s announceState) {
	b, _ := json.MarshalIndent(s, "", "  ")
	_ = os.WriteFile(announceStatePath(app), b, 0o600)
}

func ensureBirthdayField(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	if users.Fields.GetByName("birthday") != nil {
		return nil
	}
	users.Fields.Add(&core.TextField{Name: "birthday", Max: 5, Pattern: `^(\d{2}-\d{2})?$`})
	return app.Save(users)
}

// announceChat — группа новостей (создаётся при первом запуске, в ней все пользователи).
func announceChat(app core.App) (*core.Record, error) {
	if c, err := app.FindFirstRecordByFilter("chats", "description = {:m} && is_group = true", dbx.Params{"m": announceMarker}); err == nil {
		return c, nil
	}
	users, err := app.FindRecordsByFilter("users", "id != ''", "", 1000, 0)
	if err != nil || len(users) == 0 {
		return nil, err
	}
	col, err := app.FindCollectionByNameOrId("chats")
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.Id)
	}
	c := core.NewRecord(col)
	c.Set("name", announceName)
	c.Set("is_group", true)
	c.Set("members", ids)
	c.Set("description", announceMarker)
	if err := app.Save(c); err != nil {
		return nil, err
	}
	return c, nil
}

func announcePost(app core.App, text string) error {
	c, err := announceChat(app)
	if err != nil || c == nil {
		return err
	}
	col, err := app.FindCollectionByNameOrId("messages")
	if err != nil {
		return err
	}
	m := core.NewRecord(col)
	m.Set("chat", c.Id)
	m.Set("text", text)
	return app.Save(m)
}

func newsHash(date, text string) string {
	h := sha256.Sum256([]byte(date + "|" + text))
	return hex.EncodeToString(h[:8])
}

// newNews — новости из каталога, которых ещё не было (по порядку: старые первыми).
func newNews(catalog []byte, posted map[string]bool) []map[string]string {
	var c struct {
		HubNews []struct {
			Date string `json:"date"`
			Text string `json:"text"`
		} `json:"hubNews"`
	}
	if json.Unmarshal(catalog, &c) != nil {
		return nil
	}
	var out []map[string]string
	for i := len(c.HubNews) - 1; i >= 0; i-- {
		n := c.HubNews[i]
		if n.Text == "" || posted[newsHash(n.Date, n.Text)] {
			continue
		}
		out = append(out, map[string]string{"date": n.Date, "text": n.Text, "hash": newsHash(n.Date, n.Text)})
	}
	return out
}

// checkHubNews — раз в час: новые новости хаба → в группу. В первый раз только запоминает старые.
func checkHubNews(app core.App) {
	resp, err := webGet(catalogURL)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return
	}
	st := loadAnnounceState(app)
	fresh := newNews(body, st.Posted)
	for _, n := range fresh {
		if st.Seeded {
			if err := announcePost(app, "📢 "+n["text"]+"\n\nОбнови в Winter Hub."); err != nil {
				return
			}
		}
		st.Posted[n["hash"]] = true
	}
	st.Seeded = true
	saveAnnounceState(app, st)
}

// birthdayToday — пользователи, у кого сегодня день рождения (ММ-ДД).
func birthdayToday(birthdays map[string]string, now time.Time) []string {
	key := now.Format("01-02")
	// 29 февраля в невисокосный год поздравляем 28-го.
	leapLate := key == "02-28" && now.AddDate(0, 0, 1).Month() == 3
	var out []string
	for u, b := range birthdays {
		if b == key || leapLate && b == "02-29" {
			out = append(out, u)
		}
	}
	return out
}

func checkBirthdays(app core.App) {
	if time.Now().Hour() < 9 {
		return // поздравляем с утра, не ночью
	}
	users, err := app.FindRecordsByFilter("users", "birthday != ''", "", 1000, 0)
	if err != nil {
		return
	}
	bd := map[string]string{}
	names := map[string]string{}
	for _, u := range users {
		bd[u.Id] = u.GetString("birthday")
		names[u.Id] = firstNonEmpty(u.GetString("name"), u.GetString("username"))
	}
	now := time.Now()
	st := loadAnnounceState(app)
	year := now.Format("2006")
	for _, u := range birthdayToday(bd, now) {
		if st.Birthdays[u] == year {
			continue
		}
		if err := announcePost(app, "🎂 Сегодня день рождения у "+names[u]+"! Поздравляем 🎉"); err == nil {
			st.Birthdays[u] = year
			unlock(app, u, "birthday")
		}
	}
	saveAnnounceState(app, st)
}

func registerAnnounceHooks(app core.App) {
	// Новый пользователь сразу попадает в группу новостей.
	app.OnRecordAfterCreateSuccess("users").BindFunc(func(e *core.RecordEvent) error {
		if c, err := e.App.FindFirstRecordByFilter("chats", "description = {:m} && is_group = true", dbx.Params{"m": announceMarker}); err == nil {
			if !contains(c.GetStringSlice("members"), e.Record.Id) {
				c.Set("members", append(c.GetStringSlice("members"), e.Record.Id))
				_ = e.App.Save(c)
			}
		}
		return e.Next()
	})
}

func registerAnnounceRoutes(se *core.ServeEvent) {
	// Ближайшие дни рождения (у кого указан).
	se.Router.GET("/api/wc/birthdays", func(e *core.RequestEvent) error {
		users, err := e.App.FindRecordsByFilter("users", "birthday != ''", "", 1000, 0)
		if err != nil {
			return err
		}
		now := time.Now()
		out := []map[string]any{}
		for _, u := range users {
			out = append(out, map[string]any{"user": u.Id, "birthday": u.GetString("birthday"), "in": daysUntil(u.GetString("birthday"), now)})
		}
		return e.JSON(http.StatusOK, out)
	}).Bind(apis.RequireAuth("users"))
}

// daysUntil — через сколько дней ближайший день рождения ММ-ДД (0 — сегодня, -1 — непонятная дата).
func daysUntil(mmdd string, now time.Time) int {
	t, err := time.Parse("01-02", strings.TrimSpace(mmdd))
	if err != nil {
		return -1
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	next := time.Date(now.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if t.Month() == 2 && t.Day() == 29 && next.Month() != 2 {
		next = time.Date(now.Year(), 2, 28, 0, 0, 0, 0, time.UTC) // в невисокосный год — 28 февраля
	}
	if next.Before(today) {
		next = next.AddDate(1, 0, 0)
	}
	return int(next.Sub(today).Hours() / 24)
}
