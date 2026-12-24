package jsonx

import "testing"

func TestFoldKey(t *testing.T) {
	for _, pair := range [][2]string{{"result", "RESULT"}, {"result", "re\u017fult"}, {"k", "\u212a"}} {
		if FoldKey(pair[0]) != FoldKey(pair[1]) {
			t.Errorf("%q and %q must fold together", pair[0], pair[1])
		}
	}
	if FoldKey("id") == FoldKey("ie") {
		t.Error("different keys fold together")
	}
}

func TestHasUnpairedSurrogateEscape(t *testing.T) {
	for raw, want := range map[string]bool{
		`"plain"`: false, `"\ud83d\ude00"`: false, `"\\ud800"`: false,
		`"\ud800"`: true, `"\udc00"`: true, `"\ud800\u0041"`: true, `"\u12"`: true,
	} {
		if got := HasUnpairedSurrogateEscape([]byte(raw)); got != want {
			t.Errorf("%s = %v", raw, got)
		}
	}
}

func TestParseExactJSONInt64(t *testing.T) {
	for raw, want := range map[string]int64{"0": 0, " 42 ": 42, "-7": -7, "9223372036854775807": 9223372036854775807} {
		if got, err := ParseExactJSONInt64([]byte(raw)); err != nil || got != want {
			t.Errorf("%q = %d, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "-", "01", "-01", "1.0", "1e3", "+1", `"1"`, "9223372036854775808"} {
		if got, err := ParseExactJSONInt64([]byte(raw)); err == nil {
			t.Errorf("%q accepted as %d", raw, got)
		}
	}
}
