package jobs

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/pipeline"
)

// persistedItem is one upserted item and its result.
type persistedItem struct {
	In  model.FetchedItem
	Res db.ItemUpsertResult
}

// persistInput is one connector result to store inside a transaction.
type persistInput struct {
	Platform model.Platform
	Result   model.FetchResult
	RunID    *int64
	JobID    *int64 // crawl_jobs.id
	// NoSources skips item_sources (policy refreshes are not discoveries).
	NoSources bool
	// FollowUps returns extra River jobs to insert in the same transaction
	// (Reddit re-fetch and comment-tree jobs).
	FollowUps func(items []persistedItem) []river.InsertManyParams
}

type persistOutput struct {
	New, Updated int
	ProcessJobs  int
	FollowUpJobs int
	Items        []persistedItem
}

// errNoSalt keeps raw handles out of the database when the HMAC key is unset.
var errNoSalt = errors.New("AUTHOR_HASH_SALT is not set; refusing to store items")

// persistBatch stores a fetch result inside tx: every payload as a
// content-addressed snapshot, every item through UpsertItem (version bump
// only when the raw content changed; comment parents resolved to
// parent_item_id, parents in the same batch first), every discovery path in
// item_sources, then one InsertManyTx with a process_item job per new or
// changed item plus any follow-up jobs. Author handles are HMAC-hashed here;
// raw handles are never written.
func persistBatch(ctx context.Context, tx pgx.Tx, client *Client, d *Deps, in persistInput) (persistOutput, error) {
	var out persistOutput
	salt := d.Cfg.Env.AuthorHashSalt
	if salt == "" && (len(in.Result.Items) > 0 || len(in.Result.Payloads) > 0) {
		return out, connectors.Permanent(errNoSalt)
	}
	payloads := in.Result.Payloads
	snapIDs := make([]int64, len(payloads))
	for i, p := range payloads {
		// Snapshots keep the API body, minus raw author handles (hashed).
		body := scrubAuthors(p.Body, salt, string(in.Platform))
		if body == nil {
			body = []byte{}
		}
		mime := p.MIME
		if mime == "" {
			mime = "application/json"
		}
		id, _, err := db.SaveSnapshot(ctx, tx, db.Snapshot{
			SHA256: model.SHA256(body), URL: connectors.RedactURL(p.URL), MIME: mime, Raw: body,
			FetchedAt: p.FetchedAt, HTTPStatus: p.HTTPStatus,
		})
		if err != nil {
			return out, err
		}
		snapIDs[i] = id
	}

	items := in.Result.Items
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	// Posts and videos before comments so parents exist first.
	sort.SliceStable(order, func(a, b int) bool {
		return items[order[a]].Kind != model.ItemComment && items[order[b]].Kind == model.ItemComment
	})

	var runID int64
	if in.RunID != nil {
		runID = *in.RunID
	}
	ids := map[string]int64{} // external id -> item id, for items upserted in this batch
	var jobs []river.InsertManyParams
	for _, i := range order {
		it := items[i]
		if it.Platform == "" {
			it.Platform = in.Platform
		}
		platform := string(it.Platform)
		var parentID *int64
		if it.ParentExternalID != "" {
			if id, ok := ids[it.ParentExternalID]; ok {
				parentID = &id
			} else {
				id, ok, err := db.ItemIDByExternal(ctx, tx, platform, it.ParentExternalID)
				if err != nil {
					return out, err
				}
				if ok {
					parentID = &id
				} else {
					if it.Metrics == nil {
						it.Metrics = map[string]any{}
					}
					it.Metrics["parent_external_id"] = it.ParentExternalID
				}
			}
		}
		itemID, seen := ids[it.ExternalID]
		if !seen {
			r, err := db.UpsertItem(ctx, tx, db.ItemUpsert{
				Platform: platform, ExternalID: it.ExternalID, Kind: it.Kind, ParentItemID: parentID,
				URL: it.URL, Title: it.Title, BodyRaw: it.Body, BodyFormat: it.BodyFormat,
				AuthorHash:  pipeline.AuthorHash(salt, platform, it.AuthorHandle),
				PublishedAt: it.PublishedAt, Metrics: it.Metrics, Images: it.Images, Links: it.Links,
				PlatformLocation: it.PlatformLocation, RawHash: model.RawHash(it.Title, it.Body),
			})
			if err != nil {
				return out, err
			}
			itemID = r.ID
			ids[it.ExternalID] = r.ID
			out.Items = append(out.Items, persistedItem{In: it, Res: r})
			switch {
			case r.Inserted:
				out.New++
			case r.Changed:
				out.Updated++
			}
			if r.Changed {
				jobs = append(jobs, river.InsertManyParams{Args: ProcessItemArgs{ItemID: r.ID, Version: r.Version, RunID: runID}})
				out.ProcessJobs++
			}
		}
		if in.NoSources || it.DiscoveredVia == "" {
			continue
		}
		src := connectors.CanonicalSourceURL(it.SourceURL)
		if src == "" {
			return out, fmt.Errorf("item %s/%s has no source url", platform, it.ExternalID)
		}
		s := db.ItemSource{ItemID: itemID, SourceURL: src, DiscoveredVia: it.DiscoveredVia, ParentItemID: parentID,
			RunID: in.RunID, JobID: in.JobID}
		if it.Query != "" {
			q := it.Query
			s.Query = &q
		}
		if it.PayloadIndex >= 0 && it.PayloadIndex < len(payloads) {
			sid, st := snapIDs[it.PayloadIndex], payloads[it.PayloadIndex].HTTPStatus
			s.SnapshotID, s.HTTPStatus = &sid, &st
		}
		if _, err := db.UpsertItemSource(ctx, tx, s); err != nil {
			return out, err
		}
	}
	if in.FollowUps != nil {
		f := in.FollowUps(out.Items)
		out.FollowUpJobs = len(f)
		jobs = append(jobs, f...)
	}
	if len(jobs) > 0 {
		if client == nil {
			return out, errors.New("persistBatch: no River client to enqueue follow-up jobs")
		}
		if _, err := client.InsertManyTx(ctx, tx, jobs); err != nil {
			return out, fmt.Errorf("enqueue process/follow-up jobs: %w", err)
		}
	}
	return out, nil
}
