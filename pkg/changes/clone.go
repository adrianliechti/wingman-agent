package changes

import (
	"context"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
)

// Clone writes the newest commit of the repository at address to dir, which
// must not exist.
func Clone(ctx context.Context, address, dir string) error {
	return withLogin(ctx, nil, address, func(auth []client.Option) error {
		repo, err := git.PlainCloneContext(ctx, dir, &git.CloneOptions{
			URL: address, Depth: 1, SingleBranch: true, Tags: plumbing.NoTags, ClientOptions: auth,
		})
		if err != nil {
			return err
		}
		// Windows could not move the files while they are open.
		return repo.Close()
	})
}
