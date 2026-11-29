package main

import (
	"encoding/json"
	"math/rand"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// «Рисуй и угадывай» (как Skribbl / Gartic): художник выбирает слово из трёх и рисует, остальные угадывают.

const (
	drawChooseSec = 15
	drawRoundSec  = 80
	drawRevealSec = 5
	drawMaxPoints = 30000 // точек в штрихах на один рисунок
)

var drawSpec = partySpec{
	col:      "draw_games",
	prefix:   "/api/wc/draw",
	statuses: []string{"lobby", "choosing", "drawing", "reveal", "done"},
	min:      2,
	max:      12,
	invite:   "🎨 Играем в «Рисуй и угадывай»! Заходи: меню чата (⋮) → «Рисуй и угадывай».",
	extra: func(col *core.Collection, users *core.Collection) {
		col.Fields.Add(&core.RelationField{Name: "drawer", CollectionId: users.Id, MaxSelect: 1})
		col.Fields.Add(&core.NumberField{Name: "rounds", OnlyInt: true})
		col.Fields.Add(&core.TextField{Name: "hint", Max: 120})
		col.Fields.Add(&core.TextField{Name: "word_shown", Max: 60})
		col.Fields.Add(&core.JSONField{Name: "strokes", MaxSize: 1 << 20})
		col.Fields.Add(&core.JSONField{Name: "guessed", MaxSize: 4 << 10})
		col.Fields.Add(&core.JSONField{Name: "feed", MaxSize: 16 << 10})
	},
}

type drawSecret struct {
	Word    string   `json:"word"`
	Choices []string `json:"choices"`
	Order   []string `json:"order"`
}

type drawStroke struct {
	C int   `json:"c"` // цвет (номер в палитре)
	W int   `json:"w"` // толщина (номер)
	P []int `json:"p"` // x,y,x,y… в долях 0–1000
}

func readDrawSecret(g *core.Record) drawSecret {
	var s drawSecret
	_ = json.Unmarshal([]byte(g.GetString("secret")), &s)
	return s
}

// normalizeGuess: регистр, ё→е, пробелы и дефисы не важны.
func normalizeGuess(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "ё", "е")
	var b strings.Builder
	for _, r := range s {
		if r == ' ' || r == '-' || r == '.' || r == '!' || r == '?' || r == ',' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// drawHint: «_ _ _ _», часть букв открыта (позиции всегда одни и те же для слова).
func drawHint(word string, open int) string {
	rs := []rune(word)
	order := rand.New(rand.NewSource(int64(len(rs))*7919 + int64(rs[0]))).Perm(len(rs))
	show := map[int]bool{}
	for _, i := range order {
		if len(show) >= open {
			break
		}
		if rs[i] != ' ' {
			show[i] = true
		}
	}
	parts := make([]string, len(rs))
	for i, r := range rs {
		switch {
		case r == ' ':
			parts[i] = " "
		case show[i]:
			parts[i] = string(r)
		default:
			parts[i] = "_"
		}
	}
	return strings.Join(parts, " ")
}

// drawOpenLetters: сколько букв подсказать к этому моменту раунда (доля прошедшего времени 0–1).
func drawOpenLetters(word string, passed float64) int {
	n := utf8.RuneCountInString(word)
	switch {
	case n < 4:
		return 0
	case passed >= 0.75:
		return 2
	case passed >= 0.5:
		return 1
	}
	return 0
}

// drawGuessPoints: угадавшему — от 50 до 100 по скорости, художнику — 20 за каждого угадавшего.
func drawGuessPoints(leftSec, totalSec float64) int {
	if leftSec < 0 {
		leftSec = 0
	}
	return 50 + int(50*leftSec/totalSec)
}

func drawPickWords(rnd *rand.Rand, n int) []string {
	idx := rnd.Perm(len(drawWords))[:n]
	out := make([]string, n)
	for i, j := range idx {
		out[i] = drawWords[j]
	}
	return out
}

func drawFeed(g *core.Record, item map[string]any) {
	var feed []map[string]any
	_ = json.Unmarshal([]byte(g.GetString("feed")), &feed)
	feed = append(feed, item)
	if len(feed) > 40 {
		feed = feed[len(feed)-40:]
	}
	g.Set("feed", feed)
}

func drawStartRound(g *core.Record, now time.Time) {
	s := readDrawSecret(g)
	players := g.GetStringSlice("players")
	for {
		round := g.GetInt("round") + 1
		g.Set("round", round)
		if round > g.GetInt("rounds") || len(s.Order) == 0 {
			g.Set("status", "done")
			g.Set("ends", 0)
			g.Set("drawer", "")
			return
		}
		drawer := s.Order[(round-1)%len(s.Order)]
		if !contains(players, drawer) {
			continue // ушёл из игры — следующий
		}
		s.Choices = drawPickWords(rand.New(rand.NewSource(now.UnixNano())), 3)
		s.Word = ""
		g.Set("secret", s)
		g.Set("drawer", drawer)
		g.Set("status", "choosing")
		g.Set("ends", now.Add(drawChooseSec*time.Second).UnixMilli())
		g.Set("strokes", []any{})
		g.Set("guessed", []string{})
		g.Set("hint", "")
		g.Set("word_shown", "")
		return
	}
}

func drawBeginDrawing(g *core.Record, word string, now time.Time) {
	s := readDrawSecret(g)
	s.Word = word
	g.Set("secret", s)
	g.Set("status", "drawing")
	g.Set("ends", now.Add(drawRoundSec*time.Second).UnixMilli())
	g.Set("hint", drawHint(word, 0))
}

func drawEndRound(g *core.Record, now time.Time) {
	s := readDrawSecret(g)
	g.Set("status", "reveal")
	g.Set("word_shown", s.Word)
	g.Set("hint", s.Word)
	g.Set("ends", now.Add(drawRevealSec*time.Second).UnixMilli())
	drawFeed(g, map[string]any{"sys": "Слово было: " + s.Word})
}

func drawAllGuessed(g *core.Record) bool {
	var guessed []string
	_ = json.Unmarshal([]byte(g.GetString("guessed")), &guessed)
	drawer := g.GetString("drawer")
	for _, p := range g.GetStringSlice("players") {
		if p != drawer && !contains(guessed, p) {
			return false
		}
	}
	return true
}

func drawAdvance(g *core.Record, now time.Time) {
	ends := int64(g.GetInt("ends"))
	due := ends > 0 && now.UnixMilli() >= ends
	switch g.GetString("status") {
	case "choosing":
		if due {
			s := readDrawSecret(g)
			if len(s.Choices) > 0 {
				drawBeginDrawing(g, s.Choices[0], now)
			}
		}
	case "drawing":
		s := readDrawSecret(g)
		passed := 1 - float64(ends-now.UnixMilli())/float64(drawRoundSec*1000)
		g.Set("hint", drawHint(s.Word, drawOpenLetters(s.Word, passed)))
		if due || drawAllGuessed(g) {
			drawEndRound(g, now)
		}
	case "reveal":
		if due {
			drawStartRound(g, now)
		}
	}
}

func registerDraw(se *core.ServeEvent) {
	sp := drawSpec
	sp.advance = drawAdvance
	sp.onFinished = func(app core.App, g *core.Record) {
		unlock(app, partyLeader(partyScores(g)), "draw_win")
	}
	registerPartyRoutes(se, sp, map[string]func(tx core.App, g *core.Record, me string, b partyBody) error{
		"start": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("host") != me {
				return apis.NewForbiddenError("Начать может только хозяин игры", nil)
			}
			if st := g.GetString("status"); st != "lobby" && st != "done" {
				return apis.NewBadRequestError("Игра уже идёт", nil)
			}
			players := g.GetStringSlice("players")
			if len(players) < 2 {
				return apis.NewBadRequestError("Нужно минимум 2 игрока", nil)
			}
			order := append([]string(nil), players...)
			rand.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
			rounds := len(players) * 2
			if rounds > 12 {
				rounds = 12
			}
			g.Set("secret", drawSecret{Order: order})
			g.Set("rounds", rounds)
			g.Set("round", 0)
			g.Set("scores", map[string]int{})
			g.Set("feed", []any{})
			drawStartRound(g, time.Now())
			return nil
		},
		"choose": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("status") != "choosing" || g.GetString("drawer") != me {
				return apis.NewBadRequestError("Сейчас выбирает другой", nil)
			}
			s := readDrawSecret(g)
			if b.Index < 0 || b.Index >= len(s.Choices) {
				return apis.NewBadRequestError("Нет такого слова", nil)
			}
			drawBeginDrawing(g, s.Choices[b.Index], time.Now())
			return nil
		},
		"stroke": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("status") != "drawing" || g.GetString("drawer") != me {
				return apis.NewBadRequestError("Сейчас рисует другой", nil)
			}
			var cur []drawStroke
			if !b.Clear {
				_ = json.Unmarshal([]byte(g.GetString("strokes")), &cur)
			}
			var add []drawStroke
			if len(b.Strokes) > 0 {
				if err := json.Unmarshal(b.Strokes, &add); err != nil {
					return apis.NewBadRequestError("Непонятный рисунок", nil)
				}
			}
			total := 0
			for _, st := range cur {
				total += len(st.P)
			}
			for _, st := range add {
				if len(st.P) < 2 || len(st.P)%2 != 0 || st.C < 0 || st.C > 15 || st.W < 0 || st.W > 4 {
					continue
				}
				total += len(st.P)
				if total > drawMaxPoints {
					return apis.NewBadRequestError("Рисунок слишком большой — сотри и нарисуй проще", nil)
				}
				cur = append(cur, st)
			}
			if cur == nil {
				cur = []drawStroke{}
			}
			g.Set("strokes", cur)
			return nil
		},
		"guess": func(tx core.App, g *core.Record, me string, b partyBody) error {
			if g.GetString("status") != "drawing" || !contains(g.GetStringSlice("players"), me) || g.GetString("drawer") == me {
				return nil
			}
			text := strings.TrimSpace(b.Text)
			if text == "" {
				return nil
			}
			var guessed []string
			_ = json.Unmarshal([]byte(g.GetString("guessed")), &guessed)
			if contains(guessed, me) {
				return nil
			}
			s := readDrawSecret(g)
			if normalizeGuess(text) == normalizeGuess(s.Word) {
				left := float64(int64(g.GetInt("ends"))-time.Now().UnixMilli()) / 1000
				scores := partyScores(g)
				scores[me] += drawGuessPoints(left, drawRoundSec)
				drawer := g.GetString("drawer")
				scores[drawer] += 20
				g.Set("scores", scores)
				g.Set("guessed", append(guessed, me))
				drawFeed(g, map[string]any{"u": me, "ok": true})
				unlock(tx, me, "draw_guess")
				if bump(tx, drawer, "draw_guessed", 1) >= 10 {
					unlock(tx, drawer, "draw_artist")
				}
				return nil
			}
			if utf8.RuneCountInString(text) > 40 {
				text = string([]rune(text)[:40])
			}
			drawFeed(g, map[string]any{"u": me, "t": text})
			return nil
		},
	})

	// Художнику — три слова на выбор и само слово (остальным не видно).
	se.Router.GET("/api/wc/draw/secret", func(e *core.RequestEvent) error {
		g, err := e.App.FindRecordById("draw_games", e.Request.URL.Query().Get("game"))
		if err != nil {
			return e.NotFoundError("Игра не найдена", nil)
		}
		if _, ok := memberOf(e.App, g.GetString("chat"), e.Auth.Id); !ok {
			return e.ForbiddenError("Ты не в этой группе", nil)
		}
		out := map[string]any{}
		if g.GetString("drawer") == e.Auth.Id {
			s := readDrawSecret(g)
			out["choices"] = s.Choices
			out["word"] = s.Word
		}
		return e.JSON(200, out)
	}).Bind(apis.RequireAuth("users"))
}

var drawWords = []string{
	"кот", "собака", "дом", "солнце", "ёлка", "снеговик", "машина", "самолёт", "рыба", "гитара", "телефон", "компьютер",
	"пицца", "бургер", "арбуз", "банан", "яблоко", "мяч", "луна", "звезда", "облако", "дождь", "зонт", "очки", "шапка",
	"ботинок", "часы", "ключ", "замок", "меч", "щит", "корона", "дракон", "робот", "ракета", "корабль", "поезд",
	"велосипед", "мост", "гора", "вулкан", "остров", "пальма", "кактус", "цветок", "гриб", "паук", "пчела", "бабочка",
	"змея", "лягушка", "черепаха", "слон", "жираф", "пингвин", "сова", "лиса", "волк", "медведь", "заяц", "ёж", "кит",
	"акула", "осьминог", "краб", "улитка", "сердце", "молния", "радуга", "костёр", "свеча", "лампа", "книга",
	"карандаш", "ножницы", "торт", "мороженое", "чашка", "вилка", "ложка", "кровать", "стул", "стол", "окно", "дверь",
	"лестница", "флаг", "подарок", "воздушный шар", "кубик", "джойстик", "наушники", "фотоаппарат", "микрофон",
	"телевизор", "холодильник", "гантель", "штанга", "кроссовки", "рюкзак", "палатка", "компас", "карта", "сокровище",
	"пират", "ниндзя", "рыцарь", "волшебник", "призрак", "зомби", "вампир", "скелет", "тыква", "снежинка", "санки",
	"лыжи", "коньки", "хоккей", "футбол", "баскетбол", "корова", "свинья", "курица", "яйцо", "сыр", "хлеб", "кофе",
	"чайник", "магазин", "больница", "школа", "автобус", "трактор", "вертолёт", "подводная лодка", "маяк", "мельница",
	"зеркало", "часы с кукушкой", "барабан", "скрипка", "пианино", "труба", "клоун", "космонавт", "инопланетянин",
	"динозавр", "единорог", "русалка", "ангел", "чёрт", "кролик", "попугай", "орёл", "дельфин", "медуза", "морковь",
	"огурец", "помидор", "клубника", "вишня", "лимон", "ананас", "кукуруза", "картошка", "суши", "пончик", "печенье",
	"шоколад", "конфета", "носок", "перчатка", "шарф", "платье", "галстук", "кольцо", "бриллиант", "деньги", "кошелёк",
}
