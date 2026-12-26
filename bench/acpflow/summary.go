package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
)

func (r benchResult) asksBackCount() int {
	if len(r.Turns) == 0 && asksBack(r.FinalText) {
		return 1
	}
	count := 0
	for _, turn := range r.Turns {
		if asksBack(turn.FinalText) {
			count++
		}
	}
	return count
}

// Keep different efforts separate even when the gateway model name matches.
func writeSummary(w io.Writer, directories []string) error {
	type key struct{ scenario, model, effort, agent, label string }
	groups := map[key][]benchResult{}
	for _, directory := range directories {
		directory = strings.TrimSpace(directory)
		entries, err := os.ReadDir(directory)
		if err != nil {
			return err
		}
		label := filepath.Base(filepath.Clean(directory))
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".otel.json") {
				continue
			}
			contents, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				return err
			}
			var result benchResult
			if json.Unmarshal(contents, &result) != nil || result.Agent == "" || result.Scenario == "" {
				continue
			}
			k := key{result.Scenario, result.Model, result.Effort, result.Agent, label}
			groups[k] = append(groups[k], result)
		}
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		return strings.Join([]string{a.scenario, a.model, a.effort, a.agent, a.label}, "\x00") < strings.Join([]string{b.scenario, b.model, b.effort, b.agent, b.label}, "\x00")
	})

	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "SCENARIO\tMODEL/EFFORT\tAGENT\tRUNS\tPASS\tSECONDS\tREQUESTS\tLEAD\tINPUT TOK\tCACHED\tUNCACHED IN\tOUTPUT TOK\tWORKERS\tPEAK\tTOOL ERR\tFIRST IN\tINSTR B\tTOOLS B\tACTION MS\tSIGNALS")
	for _, k := range keys {
		runs := groups[k]
		passed := 0
		var seconds, requests, lead, input, output, toolErrors []float64
		var uncached, workers, peak []float64
		var firstInput, instructions, schemas, firstAction []float64
		var inputTotal, cachedTotal int64
		signals := map[string]int{}
		for _, run := range runs {
			if run.TestsPassed && run.Error == "" {
				passed++
			}
			seconds = append(seconds, float64(run.TotalMS)/1000)
			if ms, ok := run.firstAction(); ok {
				firstAction = append(firstAction, float64(ms))
			}
			observed := run.Behavior
			if observed == nil {
				continue
			}
			requests = append(requests, float64(observed.ModelRequests))
			lead = append(lead, float64(observed.LeadRequests))
			input = append(input, float64(observed.InputTokens))
			if tokens := observed.initialInput(); tokens > 0 {
				firstInput = append(firstInput, float64(tokens))
			}
			if observed.LeadRequests > 0 {
				instructions = append(instructions, float64(observed.InstructionsBytes))
				schemas = append(schemas, float64(observed.ToolSchemaBytes))
			}
			uncached = append(uncached, float64(observed.InputTokens-observed.CachedReadTokens))
			output = append(output, float64(observed.OutputTokens))
			workers = append(workers, float64(observed.Signals["worker_conversations"]))
			peak = append(peak, float64(observed.Signals["peak_worker_requests"]))
			failures := 0
			for _, count := range observed.ToolErrors {
				failures += count
			}
			toolErrors = append(toolErrors, float64(failures))
			inputTotal += observed.InputTokens
			cachedTotal += observed.CachedReadTokens
			if _, recorded := observed.Signals["asks_back"]; !recorded {
				if count := run.asksBackCount(); count > 0 {
					signals["asks_back"] += count
				}
			}
			for name, count := range observed.Signals {
				if name == "worker_conversations" || name == "peak_worker_requests" {
					continue
				}
				signals[name] += count
			}
			// How the lead waited is the point of the delegation scenarios, whether it asked that of the others.
			for _, name := range []string{"agent_wait", "agent_output", "elicit"} {
				if count := observed.ToolCalls[name]; count > 0 {
					signals[name] += count
				}
			}
		}
		cached := "-"
		if inputTotal > 0 {
			cached = fmt.Sprintf("%.0f%%", 100*float64(cachedTotal)/float64(inputTotal))
		}
		model := k.model
		if k.effort != "" {
			model += "/" + k.effort
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%d/%d\t%.1f\t%.1f\t%.1f\t%.0f\t%s\t%.0f\t%.0f\t%.1f\t%.1f\t%.1f\t%s\t%s\t%s\t%s\t%s\n",
			k.scenario, model, k.agent+"@"+k.label, len(runs), passed, len(runs),
			median(seconds), median(requests), median(lead), median(input), cached, median(uncached), median(output),
			median(workers), median(peak), median(toolErrors),
			medianOrDash(firstInput), medianOrDash(instructions), medianOrDash(schemas), medianOrDash(firstAction), formatCounts(signals))
	}
	return table.Flush()
}

// ACP timestamps restart each turn. Measure the first visible response to
// the initial prompt, ignoring internal reasoning and later turns.
func (r benchResult) firstAction() (int64, bool) {
	events := r.Events
	if len(r.Turns) > 0 {
		events = r.Turns[0].Events
	}
	for _, e := range events {
		// Older recordings included the client warning as the first message.
		if e.Kind == "tool_start" || (e.Kind == "first_message" && !modelMetadataWarning(e.Preview)) {
			return e.AtMS, true
		}
	}
	return 0, false
}

// Older results lack first_input_tokens but may still have per-request usage.
func (b *behavior) initialInput() int64 {
	if b.FirstInputTokens > 0 {
		return b.FirstInputTokens
	}
	var first requestSummary
	for _, r := range b.Requests {
		if r.Lead && (!first.Lead || r.AtMS < first.AtMS) {
			first = r
		}
	}
	return first.InputTokens
}

func medianOrDash(values []float64) string {
	if len(values) == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f", median(values))
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

func formatCounts(counts map[string]int) string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[name]))
	}
	return strings.Join(parts, " ")
}
