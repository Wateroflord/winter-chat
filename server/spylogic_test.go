package main

import (
	"math/rand"
	"testing"
)

func TestSpyDeal(t *testing.T) {
	players := []string{"a", "b", "c", "d", "e"}
	for seed := int64(0); seed < 200; seed++ {
		r := spyDeal(players, -1, rand.New(rand.NewSource(seed)))
		if !contains(players, r.Spy) {
			t.Fatalf("шпион не из игроков: %q", r.Spy)
		}
		if _, ok := r.Roles[r.Spy]; ok {
			t.Fatal("у шпиона не должно быть роли")
		}
		if len(r.Roles) != len(players)-1 {
			t.Fatalf("ролей %d, а мирных %d", len(r.Roles), len(players)-1)
		}
		loc := spyLocations[r.Loc]
		seen := map[string]bool{}
		for p, role := range r.Roles {
			if !contains(loc.Roles, role) {
				t.Fatalf("роль %q не из локации %q", role, loc.Name)
			}
			if seen[role] {
				t.Fatalf("роль %q выдана дважды при %d игроках", role, len(players))
			}
			seen[role] = true
			if p == r.Spy {
				t.Fatal("роль у шпиона")
			}
		}
		if !contains(players, r.First) {
			t.Fatal("первый ход не у игрока")
		}
	}
}

func TestSpyDealNoRepeatLocation(t *testing.T) {
	for seed := int64(0); seed < 300; seed++ {
		rnd := rand.New(rand.NewSource(seed))
		first := spyDeal([]string{"a", "b", "c"}, -1, rnd)
		next := spyDeal([]string{"a", "b", "c"}, first.Loc, rand.New(rand.NewSource(seed)))
		if next.Loc == first.Loc {
			t.Fatalf("локация повторилась подряд (seed %d)", seed)
		}
	}
}

func TestSpyDealManyPlayers(t *testing.T) {
	players := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"}
	r := spyDeal(players, -1, rand.New(rand.NewSource(1)))
	if len(r.Roles) != 11 {
		t.Fatalf("ролей %d", len(r.Roles))
	}
}

func TestSpyVerdict(t *testing.T) {
	cases := []struct {
		votes  map[string]string
		winner string
		why    string
	}{
		{map[string]string{"a": "s", "b": "s", "s": "a"}, "civ", "caught"},
		{map[string]string{"a": "b", "b": "a", "s": "a"}, "spy", "wrong"},
		{map[string]string{"a": "s", "b": "a", "s": "b"}, "spy", "tie"},
		{map[string]string{}, "spy", "tie"},
	}
	for i, c := range cases {
		w, why, _ := spyVerdict(c.votes, "s")
		if w != c.winner || why != c.why {
			t.Errorf("случай %d: %s/%s, ждали %s/%s", i, w, why, c.winner, c.why)
		}
	}
}

func TestSpyLocations(t *testing.T) {
	if len(spyLocations) < 25 {
		t.Fatalf("мало локаций: %d", len(spyLocations))
	}
	names := map[string]bool{}
	for _, l := range spyLocations {
		if names[l.Name] {
			t.Fatalf("повтор локации %q", l.Name)
		}
		names[l.Name] = true
		if len(l.Roles) < 5 {
			t.Fatalf("у %q мало ролей", l.Name)
		}
		if spyLocationIndex(l.Name) < 0 {
			t.Fatal("поиск по названию")
		}
	}
	if spyLocationIndex("Марс") != -1 {
		t.Fatal("несуществующая локация")
	}
}
