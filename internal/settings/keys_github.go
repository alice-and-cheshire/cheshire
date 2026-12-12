package settings

// keys_github.go: problem reports as GitHub issues (docs/operations.md, "Problem reports"). The
// hub reads them at every report, not only at start: a token saved on the Integrations page works
// for the next complaint without a restart.

// Names of the GitHub keys (internal/hub/reporting reads them).
const (
	GitHubToken   = "CHESHIRE_GITHUB_TOKEN"
	IssuesRepo    = "CHESHIRE_ISSUES_REPO"
	IssuesLabels  = "CHESHIRE_ISSUES_LABELS"
	IssuesReview  = "CHESHIRE_ISSUES_REVIEW"
	DefaultIssues = "alice-and-cheshire/cheshire"
)

func init() {
	Register(
		Key{Name: GitHubToken, Group: GroupGitHub, Secret: true,
			Doc: "GitHub token for problem reports: a fine-grained token with Issues read and write on the repository (a classic one with public_repo for someone else's); empty turns reports off."},
		Key{Name: IssuesRepo, Group: GroupGitHub, Default: DefaultIssues,
			Doc: "Repository (owner/name) where problem reports become issues; by default the Cheshire project itself."},
		Key{Name: IssuesLabels, Group: GroupGitHub, Default: "from-speaker",
			Doc: "Comma-separated labels of the issues; GitHub drops labels the token may not set, and the hub retries without them if refused."},
		Key{Name: IssuesReview, Group: GroupGitHub, Type: TypeBool, Default: "false",
			Doc: "Keep reports as drafts until an admin reads and sends them in the web UI; false posts them at once."},
	)
}
