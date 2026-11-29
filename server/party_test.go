package main

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestNormalizeGuess(t *testing.T) {
	cases := map[string]string{"Ёлка": "елка", "  Воздушный шар! ": "воздушныйшар", "кот": "кот", "под-водная лодка": "подводнаялодка"}
	for in, want := range cases {
		if got := normalizeGuess(in); got != want {
			t.Errorf("%q → %q, ждали %q", in, got, want)
		}
	}
	if normalizeGuess("подводная лодка") != normalizeGuess("Подводная-лодка") {
		t.Error("дефис и пробел должны совпадать")
	}
}

func TestDrawHint(t *testing.T) {
	if h := drawHint("кот", 0); h != "_ _ _" {
		t.Errorf("подсказка %q", h)
	}
	h1 := drawHint("снеговик", 1)
	if strings.Count(h1, "_") != 7 {
		t.Errorf("должна открыться одна буква: %q", h1)
	}
	if drawHint("снеговик", 1) != h1 {
		t.Error("подсказка должна быть одинаковой каждый раз")
	}
	if h := drawHint("воздушный шар", 0); !strings.Contains(h, "_   _") {
		t.Errorf("пробел между словами: %q", h)
	}
	if drawOpenLetters("кот", 0.9) != 0 || drawOpenLetters("снеговик", 0.6) != 1 || drawOpenLetters("снеговик", 0.8) != 2 || drawOpenLetters("снеговик", 0.2) != 0 {
		t.Error("число открытых букв")
	}
}

func TestDrawPointsAndWords(t *testing.T) {
	if drawGuessPoints(80, 80) != 100 || drawGuessPoints(0, 80) != 50 || drawGuessPoints(-5, 80) != 50 {
		t.Error("очки за угадывание")
	}
	seen := map[string]bool{}
	for _, w := range drawWords {
		if seen[w] {
			t.Errorf("повтор слова %q", w)
		}
		seen[w] = true
		if strings.TrimSpace(w) != w || w == "" {
			t.Errorf("пробелы в слове %q", w)
		}
	}
	if len(drawWords) < 150 {
		t.Errorf("мало слов: %d", len(drawWords))
	}
	ws := drawPickWords(rand.New(rand.NewSource(1)), 3)
	if len(ws) != 3 || ws[0] == ws[1] || ws[1] == ws[2] {
		t.Errorf("три разных слова: %v", ws)
	}
}

func TestQuizBank(t *testing.T) {
	cats := map[string]int{}
	for i, q := range quizBank {
		cats[q.Cat]++
		if len(q.Options) != 4 {
			t.Errorf("вопрос %d: вариантов %d", i, len(q.Options))
		}
		uniq := map[string]bool{}
		for _, o := range q.Options {
			if uniq[o] {
				t.Errorf("вопрос %d: повтор варианта %q", i, o)
			}
			uniq[o] = true
		}
	}
	if cats["dota"] < 15 || cats["games"] < 25 {
		t.Errorf("мало вопросов: %v", cats)
	}
	p := quizPick(rand.New(rand.NewSource(2)), "dota", 10)
	if len(p) != 10 {
		t.Fatalf("выбрано %d", len(p))
	}
	for _, i := range p {
		if quizBank[i].Cat != "dota" {
			t.Error("вопрос не из той темы")
		}
	}
	if quizPoints(quizAskSec*1000) != 1000 || quizPoints(0) != 500 {
		t.Error("очки викторины")
	}
}

func TestPartyLeader(t *testing.T) {
	if partyLeader(map[string]int{"a": 5, "b": 3}) != "a" || partyLeader(map[string]int{"a": 5, "b": 5}) != "" || partyLeader(map[string]int{}) != "" {
		t.Error("лидер")
	}
}

func TestHubNews(t *testing.T) {
	cat := []byte(`{"hubNews":[{"date":"2026-11-29","text":"Новая игра"},{"date":"2026-11-28","text":"Старое"}]}`)
	all := newNews(cat, map[string]bool{})
	if len(all) != 2 || all[0]["text"] != "Старое" {
		t.Fatalf("порядок: %v", all)
	}
	posted := map[string]bool{all[0]["hash"]: true}
	if n := newNews(cat, posted); len(n) != 1 || n[0]["text"] != "Новая игра" {
		t.Errorf("новые: %v", n)
	}
	if newNews([]byte("мусор"), nil) != nil {
		t.Error("битый каталог")
	}
}

func TestBirthdays(t *testing.T) {
	now := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)
	got := birthdayToday(map[string]string{"a": "03-05", "b": "03-06"}, now)
	if len(got) != 1 || got[0] != "a" {
		t.Errorf("сегодня: %v", got)
	}
	feb28 := time.Date(2027, 2, 28, 10, 0, 0, 0, time.UTC)
	if len(birthdayToday(map[string]string{"x": "02-29"}, feb28)) != 1 {
		t.Error("29 февраля в невисокосный год — 28-го")
	}
	if daysUntil("03-05", now) != 0 || daysUntil("03-06", now) != 1 || daysUntil("03-04", now) != 364 || daysUntil("мусор", now) != -1 {
		t.Error("дней до дня рождения")
	}
}

func TestRunnerDay(t *testing.T) {
	now := time.Date(2026, 11, 29, 23, 30, 0, 0, time.UTC)
	for _, d := range []string{"2026-11-28", "2026-11-29", "2026-11-30"} {
		if !runnerDayOK(d, now) {
			t.Errorf("%s должен подходить", d)
		}
	}
	if runnerDayOK("2026-11-20", now) || runnerDayOK("x", now) {
		t.Error("старый день не подходит")
	}
}

func TestAchievementDefs(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range achievements {
		if seen[a.Code] || a.Title == "" || a.Emoji == "" {
			t.Errorf("достижение %+v", a)
		}
		seen[a.Code] = true
	}
	if achievementByCode("spy_win") == nil || achievementByCode("нет") != nil {
		t.Error("поиск достижения")
	}
}
