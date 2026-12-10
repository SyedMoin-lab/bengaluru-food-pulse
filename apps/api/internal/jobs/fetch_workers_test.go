package jobs

import (
	"errors"
	"testing"

	"github.com/riverqueue/river"

	"food-pulse/api/internal/connectors"
	"food-pulse/api/internal/model"
)

// TestNewClientRegistersCollectionWorkers builds the production River client
// (real registry: Arctic Shift only, no YouTube/Instagram keys) and checks
// that every collection job kind is accepted for insertion, which River only
// allows for kinds with a registered worker.
func TestNewClientRegistersCollectionWorkers(t *testing.T) {
	e := newEnv(t, nil)
	client, err := NewClient(e.d)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []river.JobArgs{
		FetchArgs{TargetID: 1, Platform: model.Reddit},
		RedditCommentTreeArgs{PostID: "t3_x"},
		RedditRefetchArgs{PostID: "t3_x"},
		YouTubeRefreshArgs{},
		ScheduledRunArgs{},
		RedditPollArgs{},
	} {
		tx, err := e.d.Pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.InsertTx(e.ctx, tx, args, nil); err != nil {
			t.Errorf("insert %s: %v", args.Kind(), err)
		}
		_ = tx.Rollback(e.ctx)
	}
	if _, ok := e.col.reg[model.Reddit]; !ok {
		t.Fatal("arctic shift connector missing")
	}
	for _, p := range []model.Platform{model.YouTube, model.Instagram} {
		if _, ok := e.col.reg[p]; ok {
			t.Fatalf("%s registered without credentials", p)
		}
		if err := e.col.notConfigured(p); !errors.Is(err, connectors.ErrNotConfigured) {
			t.Fatalf("%s: no not-configured reason", p)
		}
	}
}
