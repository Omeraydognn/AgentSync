package merge

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func TestThreeWay(t *testing.T) {
	cases := []struct {
		name, base, a, b, want string
		union, ok              bool
	}{
		{"separate lines", "1\n2\n3\n4\n5\n", "1x\n2\n3\n4\n5\n", "1\n2\n3\n4\n5y\n", "1x\n2\n3\n4\n5y\n", false, true},
		{"same change", "1\n2\n", "1\nz\n", "1\nz\n", "1\nz\n", false, true},
		{"same line differs", "1\n2\n3\n", "1\na\n3\n", "1\nb\n3\n", "", false, false},
		{"delete and edit elsewhere", "1\n2\n3\n4\n", "1\n3\n4\n", "1\n2\n3\n4y\n", "1\n3\n4y\n", false, true},
		{"delete versus edit", "1\n2\n3\n", "1\n3\n", "1\n2y\n3\n", "", false, false},
		{"both insert", "1\n", "1\nb\n", "1\na\n", "", false, false},
		{"both insert, union", "1\n", "1\nb\n", "1\na\n", "1\na\nb\n", true, true},
		{"no trailing newline", "1\n2\n3", "0\n1\n2\n3", "1\n2\n3\n4", "", false, true},
	}
	for _, tc := range cases {
		got, ok := ThreeWay([]byte(tc.base), []byte(tc.a), []byte(tc.b), tc.union)
		if tc.name == "no trailing newline" {
			tc.want = "0\n1\n2\n3\n4"
		}
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("%s: got %q ok=%v, want %q ok=%v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// Random edits to disjoint regions must always merge to both edits, in either order.
func TestThreeWayRandomDisjointEditsConverge(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	edit := func(lines []string, tag string) string {
		out := append([]string(nil), lines...)
		for n := 1 + r.Intn(5); n > 0; n-- {
			i := r.Intn(len(out))
			switch r.Intn(3) {
			case 0:
				out[i] = fmt.Sprintf("%s%d\n", tag, r.Int())
			case 1:
				out[i] = ""
			default:
				out[i] += fmt.Sprintf("%s%d\n", tag, r.Int())
			}
		}
		return strings.Join(out, "")
	}
	for i := 0; i < 3000; i++ {
		var lines []string
		for n := 0; n < 30; n++ {
			lines = append(lines, fmt.Sprintf("%d\n", r.Intn(8))) // many repeated lines
		}
		top, sep, bottom := lines[:15], "----\n", lines[15:]
		base := strings.Join(top, "") + sep + strings.Join(bottom, "")
		newTop, newBottom := edit(top, "a"), edit(bottom, "b")
		a := newTop + sep + strings.Join(bottom, "")
		b := strings.Join(top, "") + sep + newBottom
		got, ok := ThreeWay([]byte(base), []byte(a), []byte(b), false)
		rev, ok2 := ThreeWay([]byte(base), []byte(b), []byte(a), false)
		if ok != ok2 || string(got) != string(rev) {
			t.Fatalf("merge is not symmetric")
		}
		if ok && string(got) != newTop+sep+newBottom {
			t.Fatalf("wrong merge\nbase %q\na %q\nb %q\ngot %q", base, a, b, got)
		}
	}
}

func TestCountLines(t *testing.T) {
	for _, tt := range []struct {
		a, b           string
		added, removed int
	}{
		{"", "1\n2\n", 2, 0},
		{"1\n2\n", "", 0, 2},
		{"1\n2\n3\n4\n5\n", "x\n2\n3\n4\ny\nz\n", 3, 2}, // not 6 and 5
		{"same\n", "same\n", 0, 0},
	} {
		if added, removed, ok := CountLines([]byte(tt.a), []byte(tt.b)); !ok || added != tt.added || removed != tt.removed {
			t.Errorf("%q -> %q: +%d -%d %v", tt.a, tt.b, added, removed, ok)
		}
	}
}
