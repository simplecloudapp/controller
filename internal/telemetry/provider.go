// Package telemetry configures and records the controller's OpenTelemetry signals.
package telemetry

import (
	"context"
	"controller-v2/internal/logger"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/resolver"
)

// Provider owns the controller's OpenTelemetry instruments and their cleanup.
type Provider struct {
	meter   metric.Meter
	tracer  trace.Tracer
	cleanup func()
	enabled bool
}

type providerDependencies struct {
	openConnection    func(string) (*grpc.ClientConn, func() error, error)
	createResource    func(context.Context) (*resource.Resource, error)
	createMetric      func(context.Context, *grpc.ClientConn) (sdkmetric.Exporter, error)
	createTrace       func(context.Context, *grpc.ClientConn) (sdktrace.SpanExporter, error)
	registerProviders func(*sdkmetric.MeterProvider, *sdktrace.TracerProvider)
}

type telemetryExporters struct {
	metric sdkmetric.Exporter
	trace  sdktrace.SpanExporter
}

// telemetryShutdownTimeout bounds normal provider cleanup and the metric
// exporter shutdown after a failed setup.
const telemetryShutdownTimeout = 30 * time.Second

// NewProvider configures OTLP exporters when an endpoint is present in the environment.
func NewProvider(ctx context.Context) (*Provider, error) {
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if endpoint == "" {
		return disabledProvider(), nil
	}

	return newEnabledProvider(ctx, endpoint, defaultProviderDependencies())
}

func disabledProvider() *Provider {
	return &Provider{
		cleanup: func() {},
		enabled: false,
	}
}

func defaultProviderDependencies() providerDependencies {
	return providerDependencies{
		openConnection: openTelemetryConnection,
		createResource: createTelemetryResource,
		createMetric: func(ctx context.Context, conn *grpc.ClientConn) (sdkmetric.Exporter, error) {
			return otlpmetricgrpc.New(
				ctx,
				otlpmetricgrpc.WithGRPCConn(conn),
				otlpmetricgrpc.WithTemporalitySelector(metricTemporalitySelector),
			)
		},
		createTrace: func(ctx context.Context, conn *grpc.ClientConn) (sdktrace.SpanExporter, error) {
			return otlptracegrpc.New(ctx, otlptracegrpc.WithGRPCConn(conn))
		},
		registerProviders: registerGlobalProviders,
	}
}

func openTelemetryConnection(endpoint string) (*grpc.ClientConn, func() error, error) {
	conn, err := grpc.NewClient(dialCompatibleTarget(endpoint),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithLocalDNSResolution(),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(100*1024*1024),
			grpc.MaxCallSendMsgSize(100*1024*1024),
		),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create gRPC connection: %w", err)
	}
	conn.Connect()

	return conn, conn.Close, nil
}

func dialCompatibleTarget(endpoint string) string {
	target, err := url.Parse(endpoint)
	if err == nil && resolver.Get(target.Scheme) != nil {
		return endpoint
	}

	return resolver.GetDefaultScheme() + ":///" + endpoint
}

func createTelemetryResource(ctx context.Context) (*resource.Resource, error) {
	return resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("controller-v2"),
			semconv.ServiceVersion("1.0.0"),
			semconv.DeploymentEnvironment(getEnvOrDefault("ENVIRONMENT", "development")),
		),
	)
}

func newEnabledProvider(
	ctx context.Context,
	endpoint string,
	dependencies providerDependencies,
) (_ *Provider, resultErr error) {
	conn, closeConnection, err := dependencies.openConnection(endpoint)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			if closeErr := closeConnection(); closeErr != nil {
				resultErr = errors.Join(
					resultErr,
					fmt.Errorf("failed to close telemetry gRPC connection: %w", closeErr),
				)
			}
		}
	}()

	res, err := dependencies.createResource(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource: %w", err)
	}

	exporters, err := createTelemetryExporters(ctx, conn, dependencies)
	if err != nil {
		return nil, err
	}

	return assembleProvider(res, exporters, closeConnection, dependencies.registerProviders), nil
}

func createTelemetryExporters(
	ctx context.Context,
	conn *grpc.ClientConn,
	dependencies providerDependencies,
) (telemetryExporters, error) {
	metricExporter, err := dependencies.createMetric(ctx, conn)
	if err != nil {
		return telemetryExporters{}, fmt.Errorf("failed to create metric exporter: %w", err)
	}

	traceExporter, err := dependencies.createTrace(ctx, conn)
	if err != nil {
		createErr := fmt.Errorf("failed to create trace exporter: %w", err)
		shutdownErr := shutdownUnusedMetricExporter(metricExporter)
		return telemetryExporters{}, errors.Join(createErr, shutdownErr)
	}

	exporters := telemetryExporters{
		metric: metricExporter,
		trace:  traceExporter,
	}
	return exporters, nil
}

// shutdownUnusedMetricExporter shuts down a metric exporter that no provider
// took over. It uses its own deadline, because the setup context may already
// be cancelled.
func shutdownUnusedMetricExporter(exporter sdkmetric.Exporter) error {
	ctx, cancel := context.WithTimeout(context.Background(), telemetryShutdownTimeout)
	defer cancel()
	return wrapExporterShutdownError("metric", exporter.Shutdown(ctx))
}

func wrapExporterShutdownError(exporter string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("failed to shutdown %s exporter: %w", exporter, err)
}

func assembleProvider(
	res *resource.Resource,
	exporters telemetryExporters,
	closeConnection func() error,
	registerProviders func(*sdkmetric.MeterProvider, *sdktrace.TracerProvider),
) *Provider {
	metricReader := sdkmetric.NewPeriodicReader(
		exporters.metric,
		sdkmetric.WithInterval(1*time.Second),
		sdkmetric.WithTimeout(10*time.Second),
	)

	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(metricReader),
		sdkmetric.WithResource(res),
	)
	tracerProvider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporters.trace),
		sdktrace.WithResource(res),
	)
	registerProviders(meterProvider, tracerProvider)

	meter := otel.Meter("controller-v2")
	tracer := otel.Tracer("controller-v2")

	return &Provider{
		meter:   meter,
		tracer:  tracer,
		cleanup: providerCleanup(meterProvider, tracerProvider, closeConnection),
		enabled: true,
	}
}

func registerGlobalProviders(
	meterProvider *sdkmetric.MeterProvider,
	tracerProvider *sdktrace.TracerProvider,
) {
	otel.SetMeterProvider(meterProvider)
	otel.SetTracerProvider(tracerProvider)
}

func providerCleanup(
	meterProvider *sdkmetric.MeterProvider,
	tracerProvider *sdktrace.TracerProvider,
	closeConnection func() error,
) func() {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetryShutdownTimeout)
		defer cancel()

		if err := meterProvider.Shutdown(ctx); err != nil {
			logger.Error("Failed to shutdown meter provider", zap.Error(err))
		}

		if err := tracerProvider.Shutdown(ctx); err != nil {
			logger.Error("Failed to shutdown tracer provider", zap.Error(err))
		}

		if err := closeConnection(); err != nil {
			logger.Error("Failed to close telemetry gRPC connection", zap.Error(err))
		}
	}
}

func metricTemporalitySelector(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	switch kind {
	case sdkmetric.InstrumentKindHistogram, sdkmetric.InstrumentKindGauge:
		return metricdata.DeltaTemporality
	default:
		return metricdata.CumulativeTemporality
	}
}

// Meter returns the provider's OpenTelemetry meter.
func (p *Provider) Meter() metric.Meter {
	return p.meter
}

// Tracer returns the provider's OpenTelemetry tracer.
func (p *Provider) Tracer() trace.Tracer {
	return p.tracer
}

// Enabled reports whether telemetry export is configured.
func (p *Provider) Enabled() bool {
	return p.enabled
}

// Cleanup flushes telemetry and releases exporter resources.
func (p *Provider) Cleanup() {
	if p.cleanup != nil {
		p.cleanup()
	}
}

func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
