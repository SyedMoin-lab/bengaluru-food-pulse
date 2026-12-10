package jobs

import (
	"context"
	"testing"

	"food-pulse/api/internal/testdb"
)

// A completed enrich job (for example one that skipped because the tier was
// off) must not block a later insert for the same item version; a pending one
// must.
func TestEnrichJobUniqueUntilCompleted(t *testing.T) {
	pool := testdb.New(t, false)
	ctx := context.Background()
	client, err := InsertOnlyClient(pool)
	if err != nil {
		t.Fatal(err)
	}
	args := EnrichLLMArgs{ItemID: 42, Version: 1, Tier: TierOllama}

	first, err := client.Insert(ctx, args, nil)
	if err != nil || first.UniqueSkippedAsDuplicate {
		t.Fatalf("first insert: %+v %v", first, err)
	}
	dup, err := client.Insert(ctx, args, nil)
	if err != nil || !dup.UniqueSkippedAsDuplicate {
		t.Fatalf("insert while pending was not deduplicated: %+v %v", dup, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE id = $1`, first.Job.ID); err != nil {
		t.Fatal(err)
	}
	again, err := client.Insert(ctx, args, nil)
	if err != nil || again.UniqueSkippedAsDuplicate {
		t.Fatalf("insert after completion was blocked: %+v %v", again, err)
	}
}
