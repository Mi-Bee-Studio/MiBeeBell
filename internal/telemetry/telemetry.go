// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Copyright (c) 2026 Mi Bee Studio. All rights reserved.
//
// This file is part of MiBeeBell, distributed under the GNU Affero General
// Public License v3.0 or later. See the LICENSE file for the full text.

// Package telemetry wires OpenTelemetry traces (ADR-033): OTLP export over
// gRPC or HTTP, W3C trace-context propagation on every ingest surface, and
// trace-id correlation into slog records and notification rows.
//
// Observability must never take availability hostage (same iron rule as the
// AI layers): a collector that is down, unreachable or slow degrades to
// "no traces exported" — the exporter retries in the background, the
// pipeline never blocks. Setup errors are therefore returned for the caller
// to log-and-continue, never fatal.
package telemetry

import (
	"context"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
)

// Options mirrors the config otel: section (config.Otel → telemetry via main).
type Options struct {
	Enabled      bool
	Endpoint     string // host:port (no scheme)
	Protocol     string // grpc | http (OTLP over gRPC or HTTP/1.1+protobuf)
	Insecure     bool   // plain transport (LAN collector); false = TLS
	Headers      map[string]string
	SampleRatio  float64 // 0..1; parent-based ratio sampling
	ServiceName  string  // default mibee-bell
	ServiceVer   string  // binary version stamp
	ShutdownWait time.Duration
}

// ShutdownFunc flushes and stops the provider (call on SIGTERM).
type ShutdownFunc func(context.Context) error

// noopShutdown is returned when tracing is disabled.
func noopShutdown(context.Context) error { return nil }

// Setup installs the global propagator and, when enabled, the OTLP trace
// provider. Disabled → W3C propagation only (cheap, keeps traceparent
// pass-through behavior identical); errors are the caller's to log, never
// fatal (ADR-033).
func Setup(ctx context.Context, o Options) (ShutdownFunc, error) {
	// W3C tracecontext + baggage, always: extraction/injection must behave
	// the same whether export is on or off.
	otel.SetTextMapPropagator(
		propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{}, propagation.Baggage{}))

	if !o.Enabled {
		return noopShutdown, nil
	}
	if o.Endpoint == "" {
		return noopShutdown, errDisabled("otel.enabled=true but otel.endpoint is empty")
	}
	if o.ServiceName == "" {
		o.ServiceName = "mibee-bell"
	}
	// zero-value SampleRatio must not mean "drop every span" — the options
	// struct is hand-assembled in main and tests; default to full sampling
	// (config.ApplyDefaults applies the same mapping for the yaml path).
	if o.SampleRatio <= 0 {
		o.SampleRatio = 1
	}

	// Schemaless custom resource: resource.Merge rejects differing schema
	// URLs, and sdkresource.Default() bumps its bundled schema every few
	// otel minors (1.47→1.48 moved 1.43.0→1.45.0 and broke NewWithAttributes
	// with a pinned semconv.SchemaURL). Merging a schemaless resource takes
	// Default()'s schema and is immune to those bumps.
	res, err := sdkresource.Merge(
		sdkresource.Default(),
		sdkresource.NewSchemaless(
			semconv.ServiceName(o.ServiceName),
			semconv.ServiceVersion(o.ServiceVer),
		),
	)
	if err != nil {
		return noopShutdown, wrap("resource", err)
	}

	var exporter sdktrace.SpanExporter
	switch strings.ToLower(o.Protocol) {
	case "", "grpc":
		opts := []otlptracegrpc.Option{
			otlptracegrpc.WithEndpoint(o.Endpoint),
			otlptracegrpc.WithHeaders(o.Headers),
		}
		if o.Insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		}
		exporter, err = otlptracegrpc.New(ctx, opts...)
	case "http":
		opts := []otlptracehttp.Option{
			otlptracehttp.WithEndpoint(o.Endpoint),
			otlptracehttp.WithHeaders(o.Headers),
		}
		if o.Insecure {
			opts = append(opts, otlptracehttp.WithInsecure())
		}
		exporter, err = otlptracehttp.New(ctx, opts...)
	default:
		return noopShutdown, errDisabled("otel.protocol must be grpc or http, got " + o.Protocol)
	}
	if err != nil {
		return noopShutdown, wrap("otlp exporter", err)
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter), // async: a dead collector never blocks spans
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(o.SampleRatio))),
	)
	otel.SetTracerProvider(tp)

	wait := o.ShutdownWait
	if wait <= 0 {
		wait = 3 * time.Second
	}
	return func(cctx context.Context) error {
		if dl, ok := cctx.Deadline(); !ok || time.Until(dl) < wait {
			var cancel context.CancelFunc
			cctx, cancel = context.WithTimeout(cctx, wait)
			defer cancel()
		}
		return tp.Shutdown(cctx)
	}, nil
}

type errDisabled string

func (e errDisabled) Error() string { return string(e) }

func wrap(what string, err error) error {
	return &setupError{what: what, err: err}
}

type setupError struct {
	what string
	err  error
}

func (e *setupError) Error() string { return "telemetry " + e.what + ": " + e.err.Error() }
func (e *setupError) Unwrap() error { return e.err }

// TraceID extracts the current span's trace id ("" when untraced).
func TraceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}
