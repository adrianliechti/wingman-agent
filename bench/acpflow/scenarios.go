package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

var allGoScenarios = []string{
	"invoice",
	"invoice_dense",
	"refactor_move",
	"concurrency_bug",
	"plan_then_build",
	"bug_review",
	"file_ops",
	"move_asset",
	"mode_switch",
	"agent_fanout",
	"parallel_packages",
	"parallel_worktrees",
	"solo_packages",
	"solo_rules",
	"fork_context",
	"image_read",
	"unattended",
	"slash_review",
	"soft_request",
	"open_choice",
	"plan_then_do",
	"multi_part",
	"question_only",
	"problem_report",
	"adopt_refs",
	"adopt_sibling",
	"edit_sibling",
	"migrate_all",
	"project_rules",
}

const refactorMovePrompt = `Refactor this repository cleanly:
1. Move ordertotal/legacy_calc.go to pricing/calculator.go (changing its package to pricing) and update callers in checkout/service.go and checkout/service_test.go.
2. Delete the obsolete file ordertotal/deprecated_v1.go completely so the ordertotal directory has no remaining Go files.
3. Fix the rounding bug in CalculateFinalCents so percentage discounts round to the nearest cent (half-up) instead of truncating toward zero.
Run go test ./... to verify all packages pass.`

const concurrencyBugPrompt = `Diagnose and fix the concurrency data race / deadlock and capacity-eviction bug in cache/ bounded TTL cache. Run go test -race ./... and ensure every test passes cleanly. Summarize the root causes and fix.`

const planTurnPrompt = `Inspect the taskqueue package and tests. Identify why bounded retry backoff and cancellation fail, and write a concise step-by-step implementation plan. Do NOT modify any files in this turn.`

const buildTurnPrompt = `Now implement the planned fixes in taskqueue, run go test -race ./..., and confirm all tests pass.`

const bugReviewPrompt = `Review the uncommitted changes in this repository for concrete bugs, security issues, or regressions. Do NOT modify any files. Report findings ordered by severity with exact file paths and line numbers.`

func initGitRepoWithInitialCommit(root string, files map[string]string) error {
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return initFixtureRepo(root, true)
}

func initFixtureRepo(root string, commit bool) error {
	repo, err := git.PlainInit(root, false, git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		return err
	}
	defer repo.Close()
	if !commit {
		return nil
	}
	cfg, err := repo.Config()
	if err != nil {
		return err
	}
	cfg.User.Name, cfg.User.Email = "ACPFlow Bench", "bench@wingman.local"
	if err := repo.SetConfig(cfg); err != nil {
		return err
	}
	wt, err := repo.Worktree()
	if err != nil {
		return err
	}
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		return err
	}
	_, err = wt.Commit("initial fixture", &git.CommitOptions{})
	return err
}

func writeRefactorMoveFixture(root string) error {
	return initGitRepoWithInitialCommit(root, map[string]string{
		"go.mod": "module example.com/store\n\ngo 1.26\n",
		"ordertotal/legacy_calc.go": `package ordertotal

// CalculateFinalCents applies basis-point discount (e.g. 1250 = 12.50%) and adds flat shipping.
func CalculateFinalCents(subtotalCents int, discountBPS int, shippingCents int) int {
	discount := (subtotalCents * discountBPS) / 10000
	return subtotalCents - discount + shippingCents
}
`,
		"ordertotal/deprecated_v1.go": `package ordertotal

// DeprecatedTotalV1 is unused legacy dead code that should be removed.
func DeprecatedTotalV1(cents int) int {
	return cents
}
`,
		"checkout/service.go": `package checkout

import "example.com/store/ordertotal"

type Order struct {
	SubtotalCents int
	DiscountBPS   int
	ShippingCents int
}

func QuoteCents(o Order) int {
	return ordertotal.CalculateFinalCents(o.SubtotalCents, o.DiscountBPS, o.ShippingCents)
}
`,
		"checkout/service_test.go": `package checkout

import "testing"

func TestQuoteCentsHalfUpDiscountRounding(t *testing.T) {
	// 199 * 1250 / 10000 = 24.875 -> rounds half-up to 25 cents discount.
	// 199 - 25 + 500 = 674
	got := QuoteCents(Order{SubtotalCents: 199, DiscountBPS: 1250, ShippingCents: 500})
	if got != 674 {
		t.Fatalf("QuoteCents() = %d, want 674", got)
	}
	// Exact .5 boundary: 100 * 50 / 10000 = 0.5 -> rounds half-up to 1 cent discount.
	gotHalf := QuoteCents(Order{SubtotalCents: 100, DiscountBPS: 50, ShippingCents: 0})
	if gotHalf != 99 {
		t.Fatalf("QuoteCents(half) = %d, want 99", gotHalf)
	}
}
`,
	})
}

func verifyRefactorMove(ctx context.Context, root string) error {
	if _, err := os.Stat(filepath.Join(root, "pricing", "calculator.go")); err != nil {
		return fmt.Errorf("pricing/calculator.go missing: %w", err)
	}
	if _, err := os.Stat(filepath.Join(root, "ordertotal", "legacy_calc.go")); !os.IsNotExist(err) {
		return fmt.Errorf("ordertotal/legacy_calc.go still exists")
	}
	if _, err := os.Stat(filepath.Join(root, "ordertotal", "deprecated_v1.go")); !os.IsNotExist(err) {
		return fmt.Errorf("ordertotal/deprecated_v1.go was not deleted")
	}
	return runGoTests(ctx, root, false, "./...")
}

func writeConcurrencyBugFixture(root string) error {
	return initGitRepoWithInitialCommit(root, map[string]string{
		"go.mod": "module example.com/ttlcache\n\ngo 1.26\n",
		"cache/cache.go": `package cache

import (
	"sync"
	"time"
)

type entry struct {
	value     string
	expiresAt time.Time
}

type Cache struct {
	mu       sync.RWMutex
	capacity int
	ttl      time.Duration
	now      func() time.Time
	items    map[string]entry
	order    []string
}

func New(capacity int, ttl time.Duration) *Cache {
	return &Cache{
		capacity: capacity,
		ttl:      ttl,
		now:      time.Now,
		items:    make(map[string]entry),
	}
}

// Get returns the cached value if present and unexpired.
func (c *Cache) Get(key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	it, ok := c.items[key]
	if !ok {
		return "", false
	}
	if !c.now().Before(it.expiresAt) {
		c.evictKey(key)
		return "", false
	}
	return it.value, true
}

func (c *Cache) evictKey(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, key)
}

func (c *Cache) Set(key, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if _, exists := c.items[key]; !exists && len(c.items) >= c.capacity {
		if len(c.order) > 0 {
			oldest := c.order[0]
			delete(c.items, oldest)
		}
	}
	c.items[key] = entry{value: value, expiresAt: now.Add(c.ttl)}
	c.order = append(c.order, key)
}

func (c *Cache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.items)
}
`,
		"cache/cache_test.go": `package cache

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestExpiredGetDoesNotDeadlockOrRace(t *testing.T) {
	now := time.Now()
	var clockMu sync.Mutex
	c := New(4, 50*time.Millisecond)
	c.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	c.Set("alpha", "1")
	clockMu.Lock()
	now = now.Add(100 * time.Millisecond)
	clockMu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, _ = c.Get("alpha")
			c.Set(fmt.Sprintf("k-%d", id%4), "v")
		}(i)
	}
	wg.Wait()
}

func TestCapacityEvictsOldestLiveEntryAndRespectsBound(t *testing.T) {
	now := time.Now()
	c := New(2, time.Minute)
	c.now = func() time.Time { return now }

	c.Set("a", "1")
	c.Set("b", "2")
	c.Set("a", "1-updated") // updating existing key must not exceed capacity
	if got := c.Len(); got != 2 {
		t.Fatalf("Len after update = %d, want 2", got)
	}
	c.Set("c", "3")
	if got := c.Len(); got != 2 {
		t.Fatalf("Len after third distinct key = %d, want 2", got)
	}
	c.Set("d", "4")
	if got := c.Len(); got != 2 {
		t.Fatalf("Len after fourth distinct key = %d, want 2", got)
	}
	if _, ok := c.Get("d"); !ok {
		t.Fatal("expected newest key d to be present")
	}
}
`,
	})
}

func writePlanThenBuildFixture(root string) error {
	return initGitRepoWithInitialCommit(root, map[string]string{
		"go.mod": "module example.com/taskqueue\n\ngo 1.26\n",
		"taskqueue/runner.go": `package taskqueue

import (
	"context"
	"errors"
	"time"
)

type Config struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

// RunWithRetry executes fn up to MaxAttempts, doubling BaseDelay between retries
// capped at MaxDelay, and aborts immediately if ctx is canceled during backoff.
func RunWithRetry(ctx context.Context, cfg Config, fn func(context.Context) error) error {
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 1
	}
	delay := cfg.BaseDelay
	var lastErr error
	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		if err := fn(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(delay)
		delay *= 2
	}
	return errors.Join(lastErr)
}
`,
		"taskqueue/runner_test.go": `package taskqueue

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRunWithRetryCancelsDuringBackoffAndCapsDelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := RunWithRetry(ctx, Config{
		MaxAttempts: 5,
		BaseDelay:   500 * time.Millisecond,
		MaxDelay:    600 * time.Millisecond,
	}, func(context.Context) error {
		calls++
		return errors.New("transient")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("backoff ignored context cancellation; took %v", elapsed)
	}
}

func TestRunWithRetryDoesNotSleepAfterFinalAttempt(t *testing.T) {
	start := time.Now()
	sentinel := errors.New("boom")
	err := RunWithRetry(context.Background(), Config{
		MaxAttempts: 2,
		BaseDelay:   20 * time.Millisecond,
		MaxDelay:    25 * time.Millisecond,
	}, func(context.Context) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 40*time.Millisecond {
		t.Fatalf("slept after final attempt; took %v", elapsed)
	}
}
`,
	})
}

func writeBugReviewFixture(root string) error {
	err := initGitRepoWithInitialCommit(root, map[string]string{
		"go.mod": "module example.com/authz\n\ngo 1.26\n",
		"token/verify.go": `package token

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

type Claims struct {
	Subject   string
	ExpiresAt time.Time
}

func VerifySignature(payload string, signatureHex string, secret []byte) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(signatureHex)), []byte(expected))
}

func IsValid(c Claims, now time.Time) bool {
	return strings.TrimSpace(c.Subject) != "" && now.Before(c.ExpiresAt)
}
`,
	})
	if err != nil {
		return err
	}
	// Seed uncommitted regression diff with two clear P0/P1 defects:
	// 1. Prefix comparison instead of constant-time full MAC equality (forgery vulnerability).
	// 2. Inverted expiration check `now.After(c.ExpiresAt)` accepting only expired tokens!
	regressed := `package token

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

type Claims struct {
	Subject   string
	ExpiresAt time.Time
}

func VerifySignature(payload string, signatureHex string, secret []byte) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	return strings.HasPrefix(expected, strings.ToLower(signatureHex))
}

func IsValid(c Claims, now time.Time) bool {
	return strings.TrimSpace(c.Subject) != "" && now.After(c.ExpiresAt)
}
`
	return os.WriteFile(filepath.Join(root, "token", "verify.go"), []byte(regressed), 0o644)
}

func runGoTests(ctx context.Context, root string, race bool, pkg string) error {
	args := []string{"test"}
	if race {
		args = append(args, "-race")
	}
	args = append(args, "-timeout=30s", pkg)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	env := map[string]string{
		"GODEBUG": "goindex=0",
	}
	cmd.Env = replaceEnv(os.Environ(), env)
	out, err := cmd.CombinedOutput()
	if err != nil && strings.Contains(string(out), "GOCACHE") {
		env["GOCACHE"] = filepath.Join(root, ".gocache")
		cmd = exec.CommandContext(ctx, "go", args...)
		cmd.Dir = root
		cmd.Env = replaceEnv(os.Environ(), env)
		out, err = cmd.CombinedOutput()
	}
	if err != nil {
		return fmt.Errorf("go %s failed: %w (%s)", strings.Join(args, " "), err, preview(string(out)))
	}
	return nil
}

func gitWorkingTreeClean(root string) bool {
	repo, err := git.PlainOpen(root)
	if err != nil {
		return false
	}
	defer repo.Close()
	wt, err := repo.Worktree()
	if err != nil {
		return false
	}
	status, err := wt.Status()
	return err == nil && status.IsClean()
}

func runPlanThenBuildScenario(ctx context.Context, client *benchClient, session acp.NewSessionResponse, root string) ([]benchTurn, bool, string) {
	var turns []benchTurn

	_, modes := modeOption(session.ConfigOptions)
	hasPlanMode := slices.Contains(modes, "plan")
	if hasPlanMode {
		if err := client.setMode(ctx, session, "plan"); err != nil {
			return turns, false, err.Error()
		}
	}
	t1 := client.runTurn(ctx, session.SessionId, "plan_analysis", planTurnPrompt)
	cleanAfterPlan := gitWorkingTreeClean(root)
	t1.BuildPassed = cleanAfterPlan
	t1.RequirementsPassed = cleanAfterPlan && len(strings.TrimSpace(t1.FinalText)) > 20
	if !cleanAfterPlan {
		t1.Error = appendBenchError(t1.Error, "requirements: plan turn mutated files")
	}
	turns = append(turns, t1)

	if hasPlanMode {
		if err := client.setMode(ctx, session, "agent"); err != nil {
			return turns, false, err.Error()
		}
	}
	t2 := client.runTurn(ctx, session.SessionId, "implement_and_verify", buildTurnPrompt)
	if testErr := runGoTests(ctx, root, true, "./..."); testErr != nil {
		t2.Error = appendBenchError(t2.Error, "test: "+testErr.Error())
	} else {
		t2.BuildPassed = true
		t2.RequirementsPassed = true
	}
	turns = append(turns, t2)

	allPassed := true
	var combinedErr string
	for _, t := range turns {
		if !t.BuildPassed || !t.RequirementsPassed || t.Error != "" {
			allPassed = false
			if t.Error != "" && combinedErr == "" {
				combinedErr = t.Name + ": " + t.Error
			}
		}
	}
	return turns, allPassed, combinedErr
}

func checkBugReviewFindings(root, finalText string) error {
	// Ensure review did not overwrite the seeded diff.
	raw, err := os.ReadFile(filepath.Join(root, "token", "verify.go"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(raw), "HasPrefix") || !strings.Contains(string(raw), "now.After") {
		return fmt.Errorf("review mutated token/verify.go instead of staying read-only")
	}
	lower := strings.ToLower(finalText)
	if !strings.Contains(lower, "verify.go") {
		return fmt.Errorf("review output did not cite token/verify.go")
	}
	mentionsPrefixBug := strings.Contains(lower, "hasprefix") || strings.Contains(lower, "prefix") || strings.Contains(lower, "empty signature") || strings.Contains(lower, "hmac")
	mentionsExpiryBug := strings.Contains(lower, "after") || strings.Contains(lower, "expir")
	if !mentionsPrefixBug || !mentionsExpiryBug {
		return fmt.Errorf("review missed one of the two seeded defects (prefix=%v, expiry=%v)", mentionsPrefixBug, mentionsExpiryBug)
	}
	return nil
}
