/**
 * Types for the Food Pulse Go API (apps/api), matching its JSON exactly.
 * Field names, nullability and envelopes come from the Go structs' json tags
 * (internal/db/api_*.go, internal/api/*.go, internal/llm/planner) and from
 * real responses of the running API. Times are RFC 3339 strings.
 */

export type Platform = "youtube" | "instagram" | "reddit";
export type TargetKind =
  | "channel"
  | "query"
  | "ig_account"
  | "hashtag"
  | "subreddit";
export type RunTrigger = "schedule" | "manual" | "catchup" | "prompt";
export type RunStatus =
  | "draft"
  | "queued"
  | "running"
  | "succeeded"
  | "partial"
  | "failed"
  | "cancelled";
export type JobStatus =
  | "queued"
  | "running"
  | "succeeded"
  | "failed"
  | "snoozed"
  | "skipped"
  | "cancelled";
export type RegionLevel =
  | "country"
  | "state"
  | "district"
  | "city"
  | "locality";
/** Merged restaurants keep their status and set merged_into. */
export type RestaurantStatus = "candidate" | "approved" | "rejected";
export type ReviewStatus = "approved" | "review" | "hidden" | "rejected";
export type ItemView = "structured" | "rendered" | "sources" | "raw";
export type ItemKind = "video" | "post" | "comment";
export type MentionMethod = "alias" | "trigram" | "ollama" | "claude" | "manual";
export type RestaurantCategory = "restaurant" | "cafe" | "bakery";

/** Every error body: {"error": "..."}; 422s add details. */
export interface ApiErrorBody {
  error: string;
  details?: FieldError[] | PlanProblem[];
  run_id?: number;
  validation?: PlanValidation;
  attempts?: PlannerAttempt[];
}

export interface FieldError {
  field: string;
  message: string;
}

// ---------- health ----------

export interface Health {
  status: "ok" | "degraded";
  db: {
    ok: boolean;
    schema_version?: number;
    server_version?: string;
    error?: string;
  };
  time: string;
}

// ---------- targets ----------

export interface Target {
  id: number;
  platform: Platform;
  kind: TargetKind;
  value: string;
  region_id: number | null;
  enabled: boolean;
  cadence: string;
  budget_items: number;
  budget_pages: number;
  created_at: string;
  updated_at: string;
}

export interface TargetsResponse {
  targets: Target[];
}

export interface CreateTargetBody {
  platform: Platform;
  kind: TargetKind;
  value: string;
  region_id?: number | null;
  enabled?: boolean;
  cadence?: string;
  budget_items?: number;
  budget_pages?: number;
}

export interface CreateTargetResponse {
  target: Target;
  created: boolean;
}

/** region_id: a number sets it, null clears it, absent leaves it. */
export interface PatchTargetBody {
  region_id?: number | null;
  enabled?: boolean;
  cadence?: string;
  budget_items?: number;
  budget_pages?: number;
}

export interface TargetResponse {
  target: Target;
}

// ---------- runs and jobs ----------

export interface Run {
  id: number;
  trigger: RunTrigger;
  user_prompt: string | null;
  plan: Plan | null;
  plan_hash: string | null;
  estimates: Record<string, unknown> | PlanEstimates | null;
  llm_cap_usd: number | null;
  llm_reserved_usd: number;
  llm_spent_usd: number;
  status: RunStatus;
  stats: RunStats | null;
  created_at: string;
  approved_at: string | null;
  started_at: string | null;
  finished_at: string | null;
}

export interface RunStats {
  jobs?: number;
  purpose?: string;
  items_new?: number;
  items_updated?: number;
  jobs_failed?: number;
  [key: string]: unknown;
}

export interface RunsResponse {
  runs: Run[];
  next_before_id: number | null;
}

export interface RunDetailResponse {
  run: Run;
  purpose: string | null;
  prompt_id: string | null;
  prompt_sha256: string | null;
  job_counts: Partial<Record<JobStatus, number>>;
}

export interface CrawlJob {
  id: number;
  run_id: number;
  target_id: number;
  river_job_id: number | null;
  status: JobStatus;
  attempts: number;
  items_new: number;
  items_updated: number;
  quota_used: number;
  error: string | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface RunJobsResponse {
  run_id: number;
  jobs: CrawlJob[];
}

export interface RunNowBody {
  platforms?: Platform[];
  target_ids?: number[];
  max_pages?: number;
  max_items?: number;
}

export interface RunNowResponse {
  run: Run;
  enqueued: number;
  duplicates: number;
  clamped: Record<string, unknown>;
}

// ---------- regions ----------

export interface RegionNode {
  id: number;
  level: RegionLevel;
  parent_id: number | null;
  name: string;
  lat: number | null;
  lon: number | null;
  pincode_prefixes: string[];
  aliases: string[];
  children?: RegionNode[];
}

export interface RegionsResponse {
  regions: RegionNode[];
}

// ---------- quotas and budget ----------

export interface Breaker {
  platform: Platform;
  state: string;
  consecutive_failures: number;
  paused_until: string | null;
  pauses_day: string | null;
  pauses_today: number;
  rate_factor: number;
  rate_factor_until: string | null;
  blocked_until: string | null;
  updated_at: string;
  effective_state: string;
  blocked: boolean;
}

export interface QuotasResponse {
  day: string;
  hour: number;
  youtube: {
    search_calls_used: number;
    search_calls_cap: number;
    search_calls_left: number;
    units_used: number;
    units_cap: number;
    units_left: number;
  };
  instagram: {
    calls_this_hour: number;
    calls_per_hour: number;
    calls_left_this_hour: number;
    calls_today: number;
  };
  arctic_shift: {
    requests_today: number;
    daily_cap: number;
    requests_left: number;
    comment_trees_today: number;
    comment_trees_cap: number;
  };
  breakers: Breaker[];
  configured: Record<Platform, boolean>;
  metrics: unknown[];
}

export interface BudgetDay {
  day: string;
  cap_usd: number;
  reserved_usd: number;
  spent_usd: number;
  has_row: boolean;
}

export interface BudgetResponse {
  day: string;
  cap_usd: number;
  reserved_usd: number;
  spent_usd: number;
  remaining_usd: number;
  last_7_days: BudgetDay[];
  ledger?: unknown;
}

// ---------- items ----------

export type ItemMetrics = Record<string, unknown>;

export interface ItemSummary {
  id: number;
  platform: Platform;
  kind: ItemKind;
  external_id: string;
  url: string | null;
  title: string | null;
  snippet: string;
  author_hash: string | null;
  published_at: string | null;
  metrics: ItemMetrics | null;
  images: string[];
  region_id: number | null;
  region_name: string | null;
  food_score: number | null;
  food_related: boolean | null;
  duplicate_of: number | null;
  mention_count: number;
  max_confidence: number | null;
  rank?: string;
}

export interface ItemsResponse {
  items: ItemSummary[];
  next_cursor: string | null;
}

export interface ItemsQuery {
  platform?: Platform;
  region?: number;
  q?: string;
  min_confidence?: number;
  include_duplicates?: boolean;
  cursor?: string;
  limit?: number;
}

export interface ItemRegion {
  id: number;
  name: string;
  level: RegionLevel;
  method: string | null;
  strength: number | null;
}

export interface Extraction {
  id: number;
  item_version: number;
  method: string;
  model: string | null;
  prompt_id: string | null;
  /** prompt_sha256, shown as the prompt version. */
  prompt_version: string | null;
  confidence: number | null;
  injection_suspected: boolean;
  output: unknown;
  created_at: string;
}

export interface Mention {
  id: number;
  restaurant_id: number;
  restaurant_name: string;
  item_id: number;
  item_title: string | null;
  item_url: string | null;
  item_platform: Platform;
  dishes: string[];
  sentiment: string | null;
  price_hint: string | null;
  evidence_span: string | null;
  confidence: number;
  method: MentionMethod;
  model: string | null;
  prompt_sha256: string | null;
  review_status: ReviewStatus;
  created_at: string;
  updated_at: string;
}

export interface ItemDetail {
  id: number;
  platform: Platform;
  kind: ItemKind;
  external_id: string;
  parent_item_id: number | null;
  title: string | null;
  url: string | null;
  author_hash: string | null;
  published_at: string | null;
  metrics: ItemMetrics | null;
  links: string[];
  images: string[];
  region: ItemRegion | null;
  food_score: number | null;
  food_related: boolean | null;
  version: number;
  duplicate_of: number | null;
  deleted_at: string | null;
  first_seen_at: string;
  last_seen_at: string;
  mentions: Mention[];
  extractions: Extraction[];
}

export interface StructuredView {
  view: "structured";
  item: ItemDetail;
}

/** Offsets into body_md: UTF-8 bytes (start/end) and runes (start_rune/end_rune). */
export interface HighlightSpan {
  kind: string;
  text: string;
  start: number;
  end: number;
  start_rune: number;
  end_rune: number;
  restaurant_id?: number;
}

export interface RenderedView {
  view: "rendered";
  item_id: number;
  title: string | null;
  url: string | null;
  body_md: string;
  body_md_bytes: number;
  body_md_runes: number;
  highlights: HighlightSpan[];
}

export interface ItemSource {
  label: string;
  id: number;
  source_url: string;
  discovered_via: string;
  query: string | null;
  run_id: number | null;
  run_trigger: RunTrigger | null;
  job_id: number | null;
  snapshot_id: number | null;
  fetched_at: string;
  http_status: number | null;
  seen_count: number;
  first_seen_at: string;
  last_seen_at: string | null;
}

export interface SourcesView {
  view: "sources";
  item_id: number;
  sources: ItemSource[];
}

export interface Snapshot {
  id: number;
  sha256: string;
  url: string | null;
  mime: string;
  fetched_at: string;
  http_status: number | null;
  size_bytes: number;
  body_encoding: "json" | "text" | "base64";
  body: unknown;
}

export interface RawView {
  view: "raw";
  item_id: number;
  snapshot: Snapshot | null;
}

export interface ItemViews {
  structured: StructuredView;
  rendered: RenderedView;
  sources: SourcesView;
  raw: RawView;
}

// ---------- restaurants and mentions ----------

export interface Restaurant {
  id: number;
  name: string;
  name_norm: string;
  region_id: number | null;
  region_name: string | null;
  category: RestaurantCategory;
  aliases: string[];
  status: RestaurantStatus;
  merged_into: number | null;
  confidence: number;
  source_count: number;
  created_at: string;
  updated_at: string;
  similarity?: number;
}

export interface RestaurantsQuery {
  region?: number;
  status?: RestaurantStatus;
  q?: string;
  include_merged?: boolean;
  limit?: number;
  offset?: number;
}

export interface RestaurantsResponse {
  restaurants: Restaurant[];
  next_offset: number | null;
}

export type PatchRestaurantBody =
  | { action: "approve" }
  | { action: "reject" }
  | { action: "merge"; into: number };

export interface PatchRestaurantResponse {
  restaurant: Restaurant;
  merged_id?: number;
  mentions_moved?: number;
  mentions_dropped?: number;
}

export interface MentionsQuery {
  restaurant_id?: number;
  item_id?: number;
  method?: MentionMethod;
  review_status?: ReviewStatus;
  min_confidence?: number;
  limit?: number;
  offset?: number;
}

export interface MentionsResponse {
  mentions: Mention[];
  next_offset: number | null;
}

// ---------- prompt plans ----------

export interface Plan {
  platforms: Platform[];
  region: { id: number; name: string; level: RegionLevel };
  queries: string[];
  subreddits: string[];
  youtube_channels: string[];
  ig_accounts: string[];
  hashtags: string[];
  date_from: string | null;
  limits: { max_pages: number; max_items: number };
}

export interface PlanChange {
  field: string;
  value?: unknown;
  to?: unknown;
  reason: string;
}

export interface PlanValidation {
  dropped: PlanChange[];
  clamped: PlanChange[];
  corrected: PlanChange[];
}

export interface PlanProblem {
  field: string;
  message: string;
}

export interface PlanEstimates {
  targets: number;
  arctic_shift_requests: number;
  youtube_search_calls: number;
  youtube_units: number;
  instagram_calls: number;
  expected_items: number;
  llm_model: string;
  llm_per_item_usd: number | null;
  llm_extraction_usd: number | null;
  planner_cost_usd: number;
  blocked_platforms: { platform: Platform; reason: string }[];
  assumed_input_tokens_per_item: number;
  assumed_output_tokens_per_item: number;
  youtube_search_calls_left?: number;
  arctic_shift_requests_left?: number;
}

export interface PlannerAttempt {
  provider: string;
  model: string;
  error?: string;
}

export interface PlanResponse {
  run: Run;
  plan: Plan;
  plan_hash: string;
  validation: PlanValidation;
  estimates: PlanEstimates;
}

export interface ApproveResponse {
  run: Run;
  targets: { target: Target; created: boolean }[];
  enqueued: number;
  duplicates: number;
}

// ---------- live events (GET /api/events, SSE) ----------

export type EventType =
  | "run_status"
  | "job_status"
  | "counters"
  | "quota"
  | "breaker"
  | "llm";

export interface PulseEvent {
  type: EventType;
  run_id?: number;
  job_id?: number;
  target_id?: number;
  platform?: Platform;
  status?: string;
  items_new?: number;
  items_updated?: number;
  quota_used?: number;
  error?: string;
  data?: Record<string, unknown>;
  at: string;
}

// ---------- dashboard (GET /api/stats/daily, /api/health/rails, /api/exceptions, /api/policy) ----------

export interface DailyRequests {
  /** YouTube quota units (non-search calls). */
  youtube: number;
  /** YouTube search.list calls (their own 100/day bucket). */
  youtube_search_calls: number;
  /** Instagram Graph API calls. */
  instagram: number;
  /** Arctic Shift HTTP requests (Reddit data). */
  reddit: number;
}

export interface DailyStat {
  /** YYYY-MM-DD, India Standard Time. */
  day: string;
  items_collected: number;
  new_restaurants: number;
  mentions: number;
  llm_spend_usd: number;
  requests: DailyRequests;
}

export interface DailyStatsResponse {
  timezone: string;
  from: string;
  to: string;
  /** Oldest first, zero-filled. */
  days: DailyStat[];
  totals: Omit<DailyStat, "day">;
  today: DailyStat & {
    llm_reserved_usd: number;
    llm_cap_usd: number;
    llm_remaining_usd: number;
  };
}

export type RailId = "youtube" | "instagram" | "arctic_shift" | "ollama" | "claude";
export type RailStatus = "ok" | "degraded" | "paused" | "off";

export interface Rail {
  id: RailId;
  name: "YouTube API" | "Instagram Graph API" | "Arctic Shift" | "Ollama" | "Claude";
  /** null for the LLM rails. */
  platform: Platform | null;
  configured: boolean;
  status: RailStatus;
  /** Why the status is not ok; null when ok. */
  status_reason: string | null;
  breaker: {
    state: "closed" | "open" | "half_open" | "stopped";
    consecutive_failures: number;
    paused_until: string | null;
    blocked_until: string | null;
  } | null;
  /** null only for Ollama. */
  quota: {
    used: number;
    limit: number;
    unit: "units" | "calls" | "requests" | "usd";
    window: "day" | "hour";
  } | null;
  last_success_at: string | null;
  last_error: { at: string; message: string } | null;
}

export interface RailsResponse {
  checked_at: string;
  /** Always five, in order: youtube, instagram, arctic_shift, ollama, claude. */
  rails: Rail[];
}

export type ExceptionType =
  | "failed_job"
  | "breaker_trip"
  | "quota_block"
  | "injection_suspected"
  | "low_confidence_mention"
  | "budget_snooze";

export interface PulseException {
  id: string;
  type: ExceptionType;
  platform: Platform | null;
  severity: "error" | "warning" | "info";
  title: string;
  detail: string;
  at: string;
  links: {
    run_id: number | null;
    /** A crawl_jobs id. */
    job_id: number | null;
    item_id: number | null;
    restaurant_id: number | null;
    mention_id: number | null;
  };
}

export interface ExceptionsQuery {
  /** Comma list of ExceptionType. */
  type?: string;
  platform?: Platform;
  since?: string;
  until?: string;
  limit?: number;
  cursor?: string;
}

export interface ExceptionsResponse {
  exceptions: PulseException[];
  next_cursor: string | null;
  types: ExceptionType[];
  since: string;
  until: string;
}

export interface Dur {
  /** Go duration, e.g. "20m0s". */
  duration: string;
  seconds: number;
}

export interface BreakerPolicy {
  platform: Platform;
  failures_before_pause: number;
  pause_for: Dur;
  pauses_before_stop: number;
  rate_limit_penalty_factor: number;
  rate_limit_penalty_for: Dur;
  backoff: {
    kind: "steps" | "exponential" | "none" | "unknown";
    steps: Dur[];
    initial: Dur | null;
    multiplier: number | null;
    max: Dur | null;
    jitter: number;
  };
}

export interface PolicyResponse {
  schedule: {
    enabled: boolean;
    days: string[];
    time: string;
    timezone: string;
    next_run_at: string | null;
    catch_up_on_start: boolean;
  };
  reddit_polling: {
    enabled: boolean;
    interval: Dur;
    per_target_window: Dur;
    final_refetch_after: Dur;
  };
  limits: {
    arctic_shift: {
      daily_requests: number;
      per_minute: number;
      min_interval: Dur;
      max_jitter: Dur;
      page_limit: number;
      comment_trees_per_day: number;
      request_timeout: Dur;
    };
    youtube: {
      daily_units: number;
      search_calls_per_day: number;
      requests_per_second: number;
      comment_pages_per_video: number;
      refresh_after: Dur;
      max_data_age: Dur;
    };
    instagram: {
      calls_per_hour: number;
      hashtags_enabled: boolean;
      media_limit: number;
    };
    per_target: {
      max_pages_per_target: number;
      max_items_per_target: number;
      max_lookback: Dur;
    };
  };
  cooldown: {
    /** Order: youtube, instagram, reddit. */
    breakers: BreakerPolicy[];
    incremental: {
      overlap: Dur;
      initial_lookback: Dur;
      search_min_new_ratio: number;
      search_low_pages: number;
    };
  };
  llm: {
    daily_cap_usd: number;
    run_cap_usd: number;
    claude_model: string;
    extract_max_tokens: number;
    tiers: { ollama: boolean; claude: boolean };
    calibration_sample_rate: number;
    low_confidence_escalation_threshold: number;
    high_value_min_score: number;
    batch_min_items: number;
    batch_poll_every: Dur;
  };
  confidence: {
    approve_at: number;
    review_at: number;
    min_trigram_similarity: number;
    priors: Record<string, number>;
  };
  region_focus: {
    regions: {
      id: number;
      name: string;
      level: RegionLevel;
      parent_id: number | null;
      parent_name: string | null;
      enabled_targets: number;
      platforms: Platform[];
    }[];
    targets_without_region: number;
    levels: { level: RegionLevel; regions: number }[];
  };
}
