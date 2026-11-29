package main

import (
	"encoding/json"
	"math/rand"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// Викторина в группе: 10 вопросов про Доту и игры, 15 секунд на ответ, очки за скорость.

const (
	quizAskSec    = 15
	quizRevealSec = 4
	quizCount     = 10
)

type quizQ struct {
	Cat     string   `json:"cat"`
	Q       string   `json:"q"`
	Options []string `json:"options"` // первый — правильный (перемешиваются при показе)
}

type quizAnswer struct {
	I  int   `json:"i"`
	Ms int64 `json:"ms"` // сколько мс осталось
}

type quizSecret struct {
	Order   []int                 `json:"order"`
	Correct int                   `json:"correct"`
	Answers map[string]quizAnswer `json:"answers"`
	Right   map[string]int        `json:"right"` // верных ответов за игру
}

var quizSpec = partySpec{
	col:      "quiz_games",
	prefix:   "/api/wc/quiz",
	statuses: []string{"lobby", "question", "reveal", "done"},
	min:      1,
	max:      12,
	invite:   "🧠 Викторина про Доту и игры! Заходи: меню чата (⋮) → «Викторина».",
	extra: func(col *core.Collection, users *core.Collection) {
		col.Fields.Add(&core.TextField{Name: "cat", Max: 20})
		col.Fields.Add(&core.JSONField{Name: "q", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "answered", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "last", MaxSize: 8 << 10})
	},
}

func readQuizSecret(g *core.Record) quizSecret {
	var s quizSecret
	_ = json.Unmarshal([]byte(g.GetString("secret")), &s)
	if s.Answers == nil {
		s.Answers = map[string]quizAnswer{}
	}
	if s.Right == nil {
		s.Right = map[string]int{}
	}
	return s
}

// quizPick: номера вопросов нужной темы (dota / games / mix), без повторов.
func quizPick(rnd *rand.Rand, cat string, n int) []int {
	var pool []int
	for i, q := range quizBank {
		if cat == "mix" || cat == "" || q.Cat == cat {
			pool = append(pool, i)
		}
	}
	rnd.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	if len(pool) > n {
		pool = pool[:n]
	}
	return pool
}

// quizPoints: верно — 500 + до 500 за скорость.
func quizPoints(leftMs int64) int {
	if leftMs < 0 {
		leftMs = 0
	}
	return 500 + int(500*leftMs/(quizAskSec*1000))
}

func quizNext(g *core.Record, now time.Time) {
	s := readQuizSecret(g)
	round := g.GetInt("round") + 1
	g.Set("round", round)
	if round > len(s.Order) {
		g.Set("status", "done")
		g.Set("ends", 0)
		g.Set("q", nil)
		return
	}
	src := quizBank[s.Order[round-1]]
	perm := rand.New(rand.NewSource(now.UnixNano())).Perm(len(src.Options))
	opts := make([]string, len(perm))
	for i, j := range perm {
		opts[i] = src.Options[j]
		if j == 0 {
			s.Correct = i
		}
	}
	s.Answers = map[string]quizAnswer{}
	g.Set("secret", s)
	g.Set("q", map[string]any{"q": src.Q, "options": opts, "cat": src.Cat, "n": round, "total": len(s.Order)})
	g.Set("answered", []string{})
	g.Set("status", "question")
	g.Set("ends", now.Add(quizAskSec*time.Second).UnixMilli())
}

func quizReveal(g *core.Record, now time.Time) {
	s := readQuizSecret(g)
	scores := partyScores(g)
	right := []string{}
	picks := map[string]int{}
	for u, a := range s.Answers {
		picks[u] = a.I
		if a.I == s.Correct {
			scores[u] += quizPoints(a.Ms)
			s.Right[u]++
			right = append(right, u)
		}
	}
	g.Set("secret", s)
	g.Set("scores", scores)
	g.Set("last", map[string]any{"correct": s.Correct, "right": right, "picks": picks})
	g.Set("status", "reveal")
	g.Set("ends", now.Add(quizRevealSec*time.Second).UnixMilli())
}

func quizAdvance(g *core.Record, now time.Time) {
	ends := int64(g.GetInt("ends"))
	due := ends > 0 && now.UnixMilli() >= ends
	switch g.GetString("status") {
	case "question":
		s := readQuizSecret(g)
		all := len(g.GetStringSlice("players")) > 0
		for _, p := range g.GetStringSlice("players") {
			if _, ok := s.Answers[p]; !ok {
				all = false
			}
		}
		if due || all {
			quizReveal(g, now)
		}
	case "reveal":
		if due {
			quizNext(g, now)
		}
	}
}

func registerQuiz(se *core.ServeEvent) {
	sp := quizSpec
	sp.advance = quizAdvance
	sp.onFinished = func(app core.App, g *core.Record) {
		s := readQuizSecret(g)
		if len(g.GetStringSlice("players")) > 1 {
			unlock(app, partyLeader(partyScores(g)), "quiz_win")
		}
		for u, n := range s.Right {
			if n == len(s.Order) && n > 0 {
				unlock(app, u, "quiz_perfect")
			}
		}
	}
	registerPartyRoutes(se, sp, map[string]func(tx core.App, g *core.Record, me string, b partyBody) error{
		"start": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("host") != me {
				return apis.NewForbiddenError("Начать может только хозяин игры", nil)
			}
			if st := g.GetString("status"); st != "lobby" && st != "done" {
				return apis.NewBadRequestError("Викторина уже идёт", nil)
			}
			cat := b.Cat
			if cat != "dota" && cat != "games" {
				cat = "mix"
			}
			now := time.Now()
			g.Set("cat", cat)
			g.Set("secret", quizSecret{Order: quizPick(rand.New(rand.NewSource(now.UnixNano())), cat, quizCount)})
			g.Set("scores", map[string]int{})
			g.Set("last", nil)
			g.Set("round", 0)
			quizNext(g, now)
			return nil
		},
		"answer": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("status") != "question" || !contains(g.GetStringSlice("players"), me) {
				return nil
			}
			s := readQuizSecret(g)
			if _, done := s.Answers[me]; done || b.Index < 0 || b.Index > 3 {
				return nil
			}
			s.Answers[me] = quizAnswer{I: b.Index, Ms: int64(g.GetInt("ends")) - time.Now().UnixMilli()}
			g.Set("secret", s)
			answered := []string{}
			for u := range s.Answers {
				answered = append(answered, u)
			}
			g.Set("answered", answered)
			return nil
		},
	})
}

// Вопросы: первый вариант — правильный. Только устойчивые факты (не меняются от патчей).
var quizBank = []quizQ{
	{"dota", "Кто выиграл самый первый The International в 2011 году?", []string{"Natus Vincere", "Alliance", "Team Liquid", "OG"}},
	{"dota", "Какая команда выиграла The International два раза подряд — в 2018 и 2019?", []string{"OG", "Team Spirit", "Evil Geniuses", "Team Secret"}},
	{"dota", "Кто выиграл The International 2021?", []string{"Team Spirit", "PSG.LGD", "Tundra Esports", "Team Liquid"}},
	{"dota", "Кто выиграл The International 2022?", []string{"Tundra Esports", "Team Secret", "OG", "Gaimin Gladiators"}},
	{"dota", "Кто выиграл The International 2013?", []string{"Alliance", "Natus Vincere", "Invictus Gaming", "Newbee"}},
	{"dota", "Кто выиграл The International 2015?", []string{"Evil Geniuses", "CDEC Gaming", "Virtus.pro", "OG"}},
	{"dota", "Кто выиграл The International 2017?", []string{"Team Liquid", "Newbee", "Virtus.pro", "Wings Gaming"}},
	{"dota", "Сколько героев в одной команде в Dota 2?", []string{"5", "4", "6", "3"}},
	{"dota", "Сколько линий на карте Dota 2?", []string{"3", "2", "4", "5"}},
	{"dota", "Что нужно разрушить, чтобы победить в Dota 2?", []string{"Древнего (Ancient)", "Все башни врага", "Казармы на одной линии", "Логово Рошана"}},
	{"dota", "Что выпадает из Рошана, когда его убивают в первый раз?", []string{"Aegis of the Immortal", "Divine Rapier", "Black King Bar", "Refresher Orb"}},
	{"dota", "Сколько сфер у Инвокера (Quas, Wex, Exort)?", []string{"3", "2", "4", "5"}},
	{"dota", "Сколько разных заклинаний может создать Инвокер?", []string{"10", "6", "9", "12"}},
	{"dota", "Как называется ультимейт Пуджа?", []string{"Dismember", "Meat Hook", "Rot", "Flesh Heap"}},
	{"dota", "Какой максимальный уровень героя в Dota 2?", []string{"30", "25", "20", "35"}},
	{"dota", "Какая компания делает Dota 2?", []string{"Valve", "Blizzard", "Riot Games", "Epic Games"}},
	{"dota", "Из чего выросла Dota?", []string{"Из карты для Warcraft III", "Из мода для StarCraft", "Из League of Legends", "Из Heroes of Might and Magic"}},
	{"dota", "Какой предмет даёт иммунитет к магии?", []string{"Black King Bar", "Blink Dagger", "Manta Style", "Aghanim's Scepter"}},
	{"dota", "Какой предмет мгновенно переносит героя на короткое расстояние?", []string{"Blink Dagger", "Boots of Travel", "Shadow Blade", "Eul's Scepter of Divinity"}},
	{"dota", "Как называются две стороны в Dota 2?", []string{"Radiant и Dire", "Light и Dark", "Order и Chaos", "Alliance и Horde"}},
	{"dota", "Какой герой бросает крюк Meat Hook?", []string{"Pudge", "Clockwerk", "Mirana", "Tiny"}},
	{"dota", "Кто такой курьер в Dota 2?", []string{"Существо, которое приносит предметы", "Нейтральный крип", "Помощник на базе", "Герой поддержки"}},
	{"dota", "Где на карте живёт Рошан?", []string{"В логове у реки", "На базе Radiant", "В центре леса Dire", "На средней линии"}},
	{"dota", "Как называется лавка, спрятанная в лесу?", []string{"Secret Shop", "Side Shop", "Black Market", "Ancient Shop"}},
	{"games", "Кто создал Minecraft?", []string{"Маркус Перссон (Notch)", "Гейб Ньюэлл", "Хидео Кодзима", "Тодд Говард"}},
	{"games", "Какая студия сделала «Ведьмака 3»?", []string{"CD Projekt RED", "Ubisoft", "BioWare", "Bethesda"}},
	{"games", "Кто придумал «Тетрис»?", []string{"Алексей Пажитнов", "Сигэру Миямото", "Джон Кармак", "Хидео Кодзима"}},
	{"games", "В каком году вышел самый первый Doom?", []string{"1993", "1989", "1996", "2000"}},
	{"games", "Какая студия сделала Half-Life?", []string{"Valve", "id Software", "Epic Games", "Bungie"}},
	{"games", "Как зовут главного героя Half-Life?", []string{"Гордон Фримен", "Мастер Чиф", "Дюк Нюкем", "Сэм Фишер"}},
	{"games", "Какая компания сделала Fortnite?", []string{"Epic Games", "Riot Games", "Valve", "Activision"}},
	{"games", "Кто сделал League of Legends?", []string{"Riot Games", "Blizzard", "Valve", "Ubisoft"}},
	{"games", "Какая студия сделала Elden Ring?", []string{"FromSoftware", "CD Projekt RED", "Capcom", "Square Enix"}},
	{"games", "Кто сделал Hollow Knight?", []string{"Team Cherry", "Supergiant Games", "Mojang", "Klei"}},
	{"games", "Кто в одиночку сделал Stardew Valley?", []string{"Эрик Бароне (ConcernedApe)", "Маркус Перссон", "Тоби Фокс", "Лукас Поуп"}},
	{"games", "Кто сделал Undertale?", []string{"Тоби Фокс", "Эрик Бароне", "Маркус Перссон", "Эдмунд Макмиллен"}},
	{"games", "Какая студия сделала Among Us?", []string{"Innersloth", "Mediatonic", "Supercell", "Rovio"}},
	{"games", "Какая студия сделала Baldur's Gate 3?", []string{"Larian Studios", "BioWare", "Obsidian", "Bethesda"}},
	{"games", "Какая компания делает Hearts of Iron IV?", []string{"Paradox", "Creative Assembly", "Firaxis", "Relic"}},
	{"games", "Какая студия сделала Garry's Mod?", []string{"Facepunch Studios", "Valve", "Mojang", "Rockstar"}},
	{"games", "Какая студия делает серию GTA?", []string{"Rockstar Games", "EA", "Ubisoft", "Activision"}},
	{"games", "Как зовут героя-водопроводчика Nintendo в красной кепке?", []string{"Марио", "Соник", "Линк", "Крэш"}},
	{"games", "Как зовут главного героя серии The Legend of Zelda?", []string{"Линк", "Зельда", "Ганон", "Марио"}},
	{"games", "На каком языке пишут скрипты в Roblox?", []string{"Luau", "Python", "C#", "JavaScript"}},
	{"games", "На каком языке обычно пишут скрипты в Unity?", []string{"C#", "Lua", "Java", "Python"}},
	{"games", "Какой компании принадлежит Steam?", []string{"Valve", "Microsoft", "Epic Games", "Electronic Arts"}},
	{"games", "Модом к какой игре был первый Counter-Strike?", []string{"Half-Life", "Quake", "Doom", "Unreal"}},
	{"games", "Какой моб в Minecraft взрывается рядом с игроком?", []string{"Крипер", "Эндермен", "Зомби", "Скелет"}},
	{"games", "Из чего строят портал в Нижний мир в Minecraft?", []string{"Обсидиан", "Бедрок", "Алмазы", "Красный камень"}},
	{"games", "Сколько городов в оригинальных «Героях меча и магии III» без дополнений?", []string{"8", "9", "7", "10"}},
	{"games", "Как зовут ведьмака из «Ведьмака 3»?", []string{"Геральт из Ривии", "Цири", "Лютик", "Эредин"}},
	{"games", "Кто написал книги о Ведьмаке?", []string{"Анджей Сапковский", "Станислав Лем", "Джордж Мартин", "Терри Пратчетт"}},
	{"games", "Как зовут синего ежа из игр Sega?", []string{"Соник", "Наклз", "Тейлз", "Шэдоу"}},
	{"games", "Какая компания делает Xbox?", []string{"Microsoft", "Sony", "Nintendo", "Sega"}},
	{"games", "Сколько игроков в команде в соревновательном Counter-Strike 2?", []string{"5", "4", "6", "8"}},
	{"games", "Как зовут искусственный интеллект из Portal?", []string{"GLaDOS", "SHODAN", "HAL 9000", "Кортана"}},
	{"games", "Какая студия сделала первый Doom?", []string{"id Software", "Valve", "Epic Games", "3D Realms"}},
	{"games", "В каком году вышел Pac-Man?", []string{"1980", "1975", "1985", "1990"}},
	{"games", "Что в играх обычно значит NPC?", []string{"Персонаж, которым управляет компьютер", "Новый уровень", "Очки опыта", "Онлайн-режим"}},
	{"games", "Какая компания делает Unreal Engine?", []string{"Epic Games", "Unity Technologies", "Valve", "Crytek"}},
}
