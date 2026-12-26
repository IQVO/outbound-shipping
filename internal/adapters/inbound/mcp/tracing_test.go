package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestToolCallsGetOneBoundedSpanWithoutErrorText(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	call := traceToolCalls(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return nil, errors.New("secret-value")
	})
	for _, name := range []string{"get_load", "secret-value"} {
		_, _ = call(context.Background(), methodCallTool, &mcp.ServerRequest[*mcp.CallToolParamsRaw]{Params: &mcp.CallToolParamsRaw{Name: name}})
	}

	spans := rec.Ended()
	if len(spans) != 2 || spans[0].Name() != "mcp.tool get_load" || spans[1].Name() != "mcp.tool unknown" {
		t.Fatalf("spans = %v", spans)
	}
	for _, s := range spans {
		if s.Status().Code != codes.Error || s.Status().Description != "tool call failed" {
			t.Errorf("status = %+v", s.Status())
		}
	}
}
