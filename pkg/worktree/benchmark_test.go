package worktree

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

// BenchmarkAgentWorktree uses a disposable clone of the current commit. No
// objects, refs, checkouts or synthetic edits are written to the source repo.
func BenchmarkAgentWorktree(b *testing.B) {
	state, err := changes.ReadState(vfs.Host, ".")
	if err != nil || state.Branch == "" {
		b.Skip("benchmark requires a local branch")
	}
	testenv.UserHome(b)
	testenv.WingmanHome(b)
	b.Setenv("PATH", b.TempDir())
	check := func(err error) {
		b.Helper()
		if err != nil {
			b.Fatal(err)
		}
	}
	path := filepath.Join(b.TempDir(), "source")
	// The local transport needs the common object store, including when
	// the benchmark itself runs in a linked checkout with its own branch.
	repo, err := git.PlainClone(path, &git.CloneOptions{
		URL: state.CommonDir, ReferenceName: plumbing.NewBranchReferenceName(state.Branch),
		SingleBranch: true, Depth: 1,
	})
	check(err)
	head, err := repo.Head()
	check(err)
	if head.Hash().String() != state.Head {
		b.Fatal("the source branch changed during setup")
	}
	idx, err := repo.Storer.Index()
	check(err)
	check(repo.Close())
	root, err := os.OpenRoot(path)
	check(err)
	defer root.Close()
	initial, err := root.ReadFile("README.md")
	check(err)
	user := append(initial, "\nuser edit\n"...)
	agent := append(bytes.Clone(user), "agent edit\n"...)
	check(root.WriteFile("user-draft.txt", []byte("draft\n"), 0o644))
	ctx := b.Context()
	var create, collect, apply time.Duration
	for b.Loop() {
		b.StopTimer()
		check(root.WriteFile("README.md", user, 0o644))
		b.StartTimer()
		start := time.Now()
		c, err := Open(ctx, path, "c0decafe-1234")
		check(err)
		_, err = c.Create(ctx)
		check(err)
		create += time.Since(start)
		b.StopTimer()
		check(os.WriteFile(filepath.Join(c.Dir, "README.md"), agent, 0o644))
		b.StartTimer()
		start = time.Now()
		p, err := c.Collect(ctx)
		check(err)
		collect += time.Since(start)
		if p == nil || len(p.Changes) != 1 {
			b.Fatalf("unexpected changes: %+v", p)
		}
		start = time.Now()
		result, err := c.Apply(ctx, root, nil, "")
		check(err)
		check(result.RecordError)
		check(c.Close())
		apply += time.Since(start)
		b.StopTimer()
		got, err := root.ReadFile("README.md")
		check(err)
		if len(result.Applied) != 1 || !bytes.Equal(got, agent) {
			b.Fatal("the combined edit was not applied")
		}
		b.StartTimer()
	}
	b.ReportMetric(float64(len(idx.Entries)), "files")
	b.ReportMetric(float64(create)/float64(b.N)/1e6, "ms/create")
	b.ReportMetric(float64(collect)/float64(b.N)/1e6, "ms/collect")
	b.ReportMetric(float64(apply)/float64(b.N)/1e6, "ms/apply")
}
