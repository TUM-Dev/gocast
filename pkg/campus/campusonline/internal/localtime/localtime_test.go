package localtime

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLocalDateTimeIsWallClockInTheGivenZone(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{`"2026-10-19T10:00:00"`, `"2026-10-19T10:00:00.000"`} {
		var l LocalDateTime
		if err := json.Unmarshal([]byte(in), &l); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		// 10:00 summer time in Berlin, not 10:00 UTC.
		if got, want := l.In(berlin), time.Date(2026, 10, 19, 8, 0, 0, 0, time.UTC); !got.Equal(want) {
			t.Errorf("%s: got %v, want %v", in, got, want)
		}
	}

	var l LocalDateTime
	if err := json.Unmarshal([]byte(`"2026-10-19T10:00:00Z"`), &l); err == nil {
		t.Error("a time with a zone was accepted, which In would misplace")
	}
}
