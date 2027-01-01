package tool

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

func TestApprovalWaitHasItsOwnSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	tel, err := telemetry.New(t.Context(), telemetry.Options{TracerProvider: provider, DisableMetrics: true})
	if err != nil {
		t.Fatal(err)
	}

	var waiting []trace.SpanID
	wait := func(ctx context.Context) {
		if len(recorder.Ended()) != len(waiting) {
			t.Error("the wait ended before its decision")
		}
		waiting = append(waiting, trace.SpanContextFromContext(ctx).SpanID())
	}
	ctx, execution := tel.StartTool(t.Context(), telemetry.ToolRequest{Name: "exec"})
	for _, elicit := range []*Elicitation{
		{Confirm: func(ctx context.Context, _ string) (bool, error) { wait(ctx); return false, nil }},
		{Review: func(ctx context.Context, _ Approval) (Verdict, error) { wait(ctx); return Verdict{}, nil }},
	} {
		if _, err := elicit.Approve(ctx, Approval{}); err != nil {
			t.Fatal(err)
		}
	}
	execution.End(telemetry.Outcome{})

	spans := recorder.Ended()
	if len(spans) != 3 {
		t.Fatalf("ended spans = %d, want two waits and their tool", len(spans))
	}
	for i, span := range spans[:2] {
		if span.Name() != "permission_wait" || span.SpanContext().SpanID() != waiting[i] || span.Parent().SpanID() != spans[2].SpanContext().SpanID() {
			t.Errorf("span %q is not the wait inside %q", span.Name(), spans[2].Name())
		}
	}
}
