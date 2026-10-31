// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Copyright (c) 2026 Mi Bee Studio. All rights reserved.
//
// This file is part of MiBeeBell, distributed under the GNU Affero General
// Public License v3.0 or later. See the LICENSE file for the full text.

package telemetry

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// traceKey namespaces the injected log attributes.
const traceKey = "trace_id"

// TraceLogHandler wraps a slog.Handler so every record emitted inside an
// active span carries trace_id + span_id (log↔trace correlation without a
// Loki/Jaeger Agent: grep either side, jump to the other).
type TraceLogHandler struct {
	next slog.Handler
}

// NewTraceLogHandler wraps next (nil → JSON handler on stderr).
func NewTraceLogHandler(next slog.Handler) *TraceLogHandler {
	if next == nil {
		next = slog.NewJSONHandler(discardWriter{}, nil)
	}
	return &TraceLogHandler{next: next}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// Enabled delegates level filtering to the wrapped handler.
func (h *TraceLogHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

// Handle injects trace_id/span_id when the context carries a valid span,
// then forwards to the wrapped handler.
func (h *TraceLogHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(
			slog.String(traceKey, sc.TraceID().String()),
			slog.String("span_id", sc.SpanID().String()),
		)
	}
	return h.next.Handle(ctx, r)
}

// WithAttrs keeps the wrapper through the wrapped handler's derivation.
func (h *TraceLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &TraceLogHandler{next: h.next.WithAttrs(attrs)}
}

// WithGroup keeps the wrapper through the wrapped handler's derivation.
func (h *TraceLogHandler) WithGroup(name string) slog.Handler {
	return &TraceLogHandler{next: h.next.WithGroup(name)}
}

var _ slog.Handler = (*TraceLogHandler)(nil)
