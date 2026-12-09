package arcticshift

import "testing"

func TestParseAggregateCount(t *testing.T) {
	cases := []struct {
		body string
		want int
	}{
		{`{"data":[{"key":"bangalorefoodies","count":"23"}]}`, 23},
		{`{"data":[{"key":"a","count":5},{"key":"b","doc_count":"7"}]}`, 12},
		{`{"data":[]}`, 0},
		{`{"data":null}`, 0},
	}
	for _, c := range cases {
		got, err := parseAggregateCount([]byte(c.body))
		if err != nil {
			t.Fatalf("%s: %v", c.body, err)
		}
		if got != c.want {
			t.Errorf("%s: got %d, want %d", c.body, got, c.want)
		}
	}
	if _, err := parseAggregateCount([]byte(`{"data":[{"key":"a","count":"many"}]}`)); err == nil {
		t.Error("non-numeric count: want an error")
	}
}

func TestIsTimeoutBody(t *testing.T) {
	if !isTimeoutBody([]byte(`{"data":null,"error":"Timeout. Maybe slow down a bit"}`)) {
		t.Error("Arctic Shift's slow-down answer is a timeout")
	}
	if isTimeoutBody([]byte(`{"data":[]}`)) {
		t.Error("empty data is not a timeout")
	}
}
