package doctor

// CheckStatus represents the severity/outcome of a single doctor check.
type CheckStatus string

const (
	StatusOK    CheckStatus = "ok"
	StatusWarn  CheckStatus = "warn"
	StatusError CheckStatus = "error"
	StatusSkip  CheckStatus = "skip"
)

// CheckItem represents a single diagnostic check result.
type CheckItem struct {
	Name   string
	Status CheckStatus
	Detail string
}

// DoctorReport holds all diagnostic check items and the overall process exit code.
type DoctorReport struct {
	Items    []CheckItem
	ExitCode int
}

// Snapshot captures read-only filesystem and Git state collected by the Infra layer.
type Snapshot struct {
	RepoRoot            string
	IsGit               bool
	GitError            string
	ShioriDirExists     bool
	IndexExists         bool
	IndexData           []byte
	IndexReadErr        string
	ManifestExists      bool
	ManifestData        []byte
	ManifestReadErr     string
	LockExists          bool
	GitignoreExists     bool
	GitignoreIsSymlink  bool
	GitignoreData       []byte
	GitignoreReadErr    string
	ConfiguredHooksPath string
	HooksDir            string
	PreCommitExists     bool
	PreCommitIsSymlink  bool
	PreCommitData       []byte
	PreCommitReadErr    string
}
