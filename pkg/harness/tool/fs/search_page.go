package fs

import (
	"fmt"
	"math"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// Leave room for the result count and continuation notice.
const searchResultBudget = tool.MaxInlineResultBytes - 1024

type searchPage struct {
	skip, limit          int
	entries              []string
	bytes                int
	truncated, byteLimit bool
	err                  error
}

func (p *searchPage) add(entry string) bool {
	if p.skip > 0 {
		p.skip--
		return true
	}
	if len(p.entries) >= p.limit {
		p.truncated = true
		return false
	}
	if len(entry)+1 > searchResultBudget-p.bytes {
		p.truncated, p.byteLimit = true, true
		if len(p.entries) == 0 {
			p.err = fmt.Errorf("a search result exceeds the output byte limit; use a shorter search path")
		}
		return false
	}
	p.entries = append(p.entries, entry)
	p.bytes += len(entry) + 1
	return true
}

func searchSaturatingAdd(a, b int) int {
	if b > math.MaxInt-a {
		return math.MaxInt
	}
	return a + b
}

// Keep at most one page beyond the offset plus one entry to detect overflow.
// Each path takes at least one byte, including its line separator.
func (p *searchPage) retainFiles() int {
	return searchSaturatingAdd(p.skip, min(p.limit, searchResultBudget)+1)
}

func (p *searchPage) addFiles(files globResults) {
	slices.SortFunc(files, compareGlobFiles)
	for _, file := range files {
		if !p.add(file.path) {
			break
		}
	}
}
