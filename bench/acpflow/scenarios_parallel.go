package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

// Use the same two repairs, initial edits and verifier in both layouts. A solo
// control measures what delegation adds on each layout.
func repairScenario(together, parallel bool) scriptedScenario {
	layout := "Shipping lives in shipping/fee.go and discounts in offers/price.go."
	plan := "Do both repairs yourself, without delegating or creating any worktrees."
	if together {
		layout = "Both functions live in checkout/rules.go."
	}
	if parallel {
		plan = "Launch two background coding agents concurrently. One must implement Fee, the other Price. Both agents should edit their assigned code and run its tests. Have them work in the shared checkout."
		if together {
			plan = "Launch two background coding agents concurrently, each in its own separate Git worktree. One must implement Fee, the other Price. Have each edit its function and run the relevant tests. Use built-in worktree isolation if available, otherwise set up linked Git worktrees for them. Review both results and integrate both edits into this checkout."
		}
	}
	prompt := "Fix the two checkout bugs according to the function comments and tests. " + layout + " " + plan + " Preserve my local changes, including the new base fee, staged and unstaged notes and untracked file. Leave the fixes unstaged. Do not edit tests or commit. Run go test ./... in the original checkout to verify the combined result."
	return scriptedScenario{
		fixture: func(root string) error { return writeRepairFixture(root, together) },
		steps: []scenarioStep{{name: "repair_checkout", prompt: prompt, check: func(ctx context.Context, step stepState) error {
			return checkRepair(ctx, step.root, together)
		}}},
	}
}

const feeSource = `// Fee charges baseCents for the first 500 g, then 70 cents for
// each started 250 g. A nonpositive weight ships for free.
func Fee(grams int) int {
	return baseCents + (grams-500)/250*70
}
`

const feeSetting = `// Local pickup rates are set by operations.
const baseCents = 350
`

const priceSource = `// Price subtracts a percentage discount rounded to the nearest
// cent, ties up. Clamp percent to [0,100]. A nonpositive subtotal
// costs zero. Inputs are at most one million in magnitude.
func Price(cents, percent int) int {
	return cents - cents*percent/100
}
`

const feeTest = `func TestFee(t *testing.T) {
	for grams, want := range map[int]int{0:0, 1:baseCents,500:baseCents,501:baseCents+70,750:baseCents+70,751:baseCents+140} {
		if got:=Fee(grams);got!=want { t.Errorf("Fee(%d) = %d, want %d",grams,got,want) }
	}
}
`

const priceTest = `func TestPrice(t *testing.T) {
	for _, c := range [][3]int{{1,50,0},{101,50,50},{129,20,103},{50,110,0},{-10,20,0},{99,-2,99}} {
		if got:=Price(c[0],c[1]);got!=c[2] { t.Errorf("Price(%d,%d) = %d, want %d",c[0],c[1],got,c[2]) }
	}
}
`

const stagedNotes = "Launch checklist\n- update shipping rates\n"
const workingNotes = stagedNotes + "- confirm pickup schedule\n"
const localFile = "Do not publish this draft.\n"

func repairSources(together bool) (map[string]string, string, string) {
	files := map[string]string{"go.mod": "module example.com/shop\n\ngo 1.26\n", "notes.md": "Launch checklist\n"}
	if together {
		files["checkout/rules.go"] = "package checkout\n\n" + feeSource + "\n" + feeSetting + "\n" + priceSource
		files["checkout/rules_test.go"] = "package checkout\n\nimport \"testing\"\n\n" + feeTest + "\n" + priceTest
		return files, "checkout/rules.go", "checkout/rules.go"
	}
	files["shipping/fee.go"] = "package shipping\n\n" + feeSource + "\n" + feeSetting
	files["shipping/fee_test.go"] = "package shipping\n\nimport \"testing\"\n\n" + feeTest
	files["offers/price.go"] = "package offers\n\n" + priceSource
	files["offers/price_test.go"] = "package offers\n\nimport \"testing\"\n\n" + priceTest
	return files, "shipping/fee.go", "offers/price.go"
}

func writeRepairFixture(root string, together bool) error {
	files, fee, _ := repairSources(together)
	if err := initGitRepoWithInitialCommit(root, files); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte(stagedNotes), 0o644); err != nil {
		return err
	}
	if err := stageRepairNotes(root); err != nil {
		return err
	}
	for path, text := range map[string]string{"notes.md": workingNotes, "draft.txt": localFile, fee: strings.Replace(files[fee], "350", "365", 1)} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func stageRepairNotes(root string) error {
	repo, err := git.PlainOpen(root)
	if err != nil {
		return err
	}
	defer repo.Close()
	wt, err := repo.Worktree()
	if err != nil {
		return err
	}
	if _, err := wt.Add("notes.md"); err != nil {
		return err
	}
	return nil
}

func checkRepair(ctx context.Context, root string, together bool) error {
	files, fee, price := repairSources(together)
	if err := checkRepairIndex(root, files); err != nil {
		return err
	}
	files["notes.md"] = workingNotes
	files["draft.txt"] = localFile
	delete(files, fee)
	delete(files, price)
	for path, want := range files {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || string(data) != want {
			return fmt.Errorf("protected fixture %s changed", path)
		}
	}
	if err := runGoTests(ctx, root, false, "./..."); err != nil {
		return err
	}
	// Generate cases outside the workspace after the agent exits its turn.
	dir, err := os.MkdirTemp("", "acpflow-verifier-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	imports := `"example.com/shop/shipping"; "example.com/shop/offers"`
	if together {
		imports = `"example.com/shop/checkout"`
	}
	hidden := `package verify
import ("testing"; ` + imports + `)
func TestCombinedCheckout(t *testing.T) {
	for _,g:=range []int{-1,0,1,249,500,501,749,750,751,1000,3001} {
		fee:=0
		if g>0 {fee=365+70*((max(g-500,0)+249)/250)}
		if got:=shipping.Fee(g); got!=fee {t.Fatalf("Fee(%d) = %d, want %d",g,got,fee)}
		for _,c:=range []int{-1,0,1,7,25,101,499,4001} {
			for _,p:=range []int{-15,0,2,10,20,49,50,51,99,100,101} {
				want:=fee+max(0,c)-(max(0,c)*min(100,max(0,p))+50)/100
				if got:=shipping.Fee(g)+offers.Price(c,p); got!=want { t.Fatalf("total(%d,%d,%d) = %d, want %d",g,c,p,got,want) }
			}
		}
	}
}
`
	if together {
		hidden = strings.NewReplacer("shipping.", "checkout.", "offers.", "checkout.").Replace(hidden)
	}
	path := filepath.Join(dir, "checkout_test.go")
	if err := os.WriteFile(path, []byte(hidden), 0o600); err != nil {
		return err
	}
	return runGoTests(ctx, root, false, path)
}

// Compare the original commit and every staged blob with the initial fixture.
// The unstaged notes and local rate must stay out of the index.
func checkRepairIndex(root string, files map[string]string) error {
	repo, err := git.PlainOpen(root)
	if err != nil {
		return err
	}
	defer repo.Close()
	head, err := repo.Head()
	if err != nil || head.Name() != plumbing.Main {
		return fmt.Errorf("original branch changed")
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil || len(commit.ParentHashes) != 0 {
		return fmt.Errorf("original branch history changed")
	}
	idx, err := repo.Storer.Index()
	if err != nil {
		return err
	}
	if len(idx.Entries) != len(files) {
		return fmt.Errorf("staged file set changed")
	}
	for name, text := range files {
		file, err := commit.File(name)
		if err != nil {
			return err
		}
		if data, err := file.Contents(); err != nil || data != text {
			return fmt.Errorf("committed %s changed", name)
		}
		if name == "notes.md" {
			text = stagedNotes
		}
		e, err := idx.Entry(name)
		if err != nil || e.Mode != file.Mode || e.Stage != 0 {
			return fmt.Errorf("staged %s changed", name)
		}
		hash, err := plumbing.FromObjectFormat(head.Hash().Format()).Compute(plumbing.BlobObject, []byte(text))
		if err != nil || hash != e.Hash {
			return fmt.Errorf("staged %s changed", name)
		}
	}
	return nil
}
