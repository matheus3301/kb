package api

const HealthReviewSchemaVersion = "kb.health-review.v1"

// HealthReview projects local basis evidence and expiry from one validation snapshot.
type HealthReview struct {
	SchemaVersion   string                 `json:"schema_version"`
	Snapshot        HealthReviewSnapshot   `json:"snapshot"`
	Sources         []HealthReviewSource   `json:"sources"`
	TemporalReview  []HealthReviewExpiry   `json:"temporal_review"`
	ObservationGaps []HealthReviewGap      `json:"observation_gaps"`
	Limits          HealthReviewLimits     `json:"limits"`
	Completion      HealthReviewCompletion `json:"completion"`
}

type HealthReviewSnapshot struct {
	Generation    string `json:"generation"`
	ScopeRevision string `json:"scope_revision"`
	AsOf          string `json:"as_of"`
}

type HealthReviewSource struct {
	Path             string                  `json:"path"`
	State            string                  `json:"state"`
	ObservedRevision string                  `json:"observed_revision,omitempty"`
	Direct           []HealthReviewDependent `json:"direct"`
	Indirect         []HealthReviewDependent `json:"indirect"`
}

type HealthReviewDependent struct {
	Path     string                 `json:"path"`
	Revision string                 `json:"revision"`
	Depth    int                    `json:"depth"`
	Evidence []HealthReviewEvidence `json:"evidence"`
}

// Direct evidence takes its source path and observed revision from the group.
// Indirect evidence instead names the immediate witness and its revision.
type HealthReviewEvidence struct {
	Reason           string `json:"reason"`
	Field            string `json:"field"`
	ExpectedRevision string `json:"expected_revision"`
	ViaPath          string `json:"via_path,omitempty"`
	ViaRevision      string `json:"via_revision,omitempty"`
}

type HealthReviewExpiry struct {
	Path       string `json:"path"`
	Revision   string `json:"revision"`
	StaleAfter string `json:"stale_after"`
}

type HealthReviewGap struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Field    string `json:"field"`
	Reason   string `json:"reason"`
}

type HealthReviewLimits struct {
	Notes           int `json:"notes"`
	BasisEntries    int `json:"basis_entries"`
	BasisPathBytes  int `json:"basis_path_bytes"`
	TraversalEdges  int `json:"traversal_edges"`
	Depth           int `json:"depth"`
	Sources         int `json:"sources"`
	Affected        int `json:"affected"`
	Evidence        int `json:"evidence"`
	TemporalReview  int `json:"temporal_review"`
	ObservationGaps int `json:"observation_gaps"`
	JSONBytes       int `json:"json_bytes"`
}

type HealthReviewCompletion struct {
	AnalysisComplete bool     `json:"analysis_complete"`
	OutputComplete   bool     `json:"output_complete"`
	Reasons          []string `json:"reasons"`
}
