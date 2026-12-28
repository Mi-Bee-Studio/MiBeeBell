// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Copyright (c) 2026 Mi Bee Studio. All rights reserved.
//
// This file is part of MiBeeBell, distributed under the GNU Affero General
// Public License v3.0 or later. See the LICENSE file for the full text.

package telemetry

import (
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// statusRecorder captures the response code for span attributes.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Flush forwards http.Flusher so SSE (/api/stream) survives the wrap —
// the type assertion in the handler would fail otherwise and every stream
// would 500 "streaming unsupported" on both the TCP and gateway listeners.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// redactPath masks credential-bearing path segments before they land in
// span attributes (ADR-033 leak fix): ingest tokens ride the URL, so an
// unredacted url.path would publish every token to the trace backend.
func redactPath(p string) string {
	if strings.HasPrefix(p, "/api/ingest/webhook/") {
		return "/api/ingest/webhook/***"
	}
	// the universal hook entry carries the token in the first path segment
	// and Bark path-form content after it — mask the whole thing
	if strings.HasPrefix(p, "/hook/") {
		return "/hook/***"
	}
	if strings.HasPrefix(p, "/api/ingest/heartbeat/") {
		return "/api/ingest/heartbeat/***"
	}
	return p
}

// HTTPMiddleware wraps one handler with a server span: extracts the W3C
// traceparent (a sender like MiBeeSteward continues its trace here), records
// method/route/status, and injects the resulting traceparent into the
// RESPONSE headers so the sender can correlate (ADR-033).
func HTTPMiddleware(route string, next http.Handler) http.Handler {
	tr := otel.Tracer("mibee-bell/http")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tr.Start(ctx, "bell.http",
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				// W3C stable HTTP semantic keys, spelled literally so the
				// semconv package version never gates compilation
				attribute.String("http.request.method", r.Method),
				attribute.String("url.path", redactPath(r.URL.Path)),
				attribute.String("bell.route", route),
			))
		defer span.End()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		// the next handler (and anything it calls with r.Context()) joins
		// the incoming trace
		next.ServeHTTP(rec, r.WithContext(ctx))

		// echo the trace context back for client-side correlation
		otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(rec.Header()))
		span.SetAttributes(attribute.Int("http.response.status_code", rec.status))
		if rec.status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, "http 5xx")
		}
	})
}
