package callback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSend(t *testing.T) {
	for _, c := range []struct {
		name     string
		statuses []int
		wantErr  bool
		calls    int
	}{
		{"accepted", []int{200}, false, 1},
		{"stale attempt", []int{409}, false, 1},
		{"bad signature is final", []int{401}, true, 1},
		{"server error then accepted", []int{500, 503, 200}, false, 3},
		{"gives up", []int{500, 500, 500, 500, 500}, true, 5},
	} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.statuses[calls])
			calls++
		}))
		err := Target{URL: srv.URL, Key: "k", Expires: "1", Backoff: time.Millisecond}.Send(context.Background(), Report{Status: "failed"})
		srv.Close()
		if (err != nil) != c.wantErr || calls != c.calls {
			t.Errorf("%s: err = %v, calls = %d", c.name, err, calls)
		}
	}
}
