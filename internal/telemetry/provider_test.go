package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
)

func TestNewEnabledProviderClosesConnectionAfterPartialInitialization(t *testing.T) {
	t.Parallel()

	for _, failureStage := range []string{"resource", "metric", "trace"} {
		t.Run(failureStage, func(t *testing.T) {
			t.Parallel()

			setupErr := errors.New("setup failed")
			closeCalls := 0
			dependencies := failingProviderDependencies(failureStage, setupErr, func() error {
				closeCalls++
				return nil
			})

			provider, err := newEnabledProvider(context.Background(), "collector:4317", dependencies)

			require.Nil(t, provider)
			require.ErrorIs(t, err, setupErr)
			require.Equal(t, 1, closeCalls)
		})
	}
}

func TestNewEnabledProviderShutsDownMetricExporterBeforeClosingConnection(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("trace setup failed")
	recorder := &exporterShutdownRecorder{}
	dependencies := recorder.dependencies("trace", setupErr, nil)
	setupCtx, cancelSetup := context.WithCancel(context.Background())
	cancelSetup()
	startedAt := time.Now()

	provider, err := newEnabledProvider(setupCtx, "collector:4317", dependencies)

	require.Nil(t, provider)
	require.ErrorIs(t, err, setupErr)
	require.Equal(t, []string{"shutdown metric", "close connection"}, recorder.events)
	require.Len(t, recorder.shutdownDeadlines, 1)
	deadline := recorder.shutdownDeadlines[0]
	require.False(t, deadline.IsZero(), "exporter shutdown must receive a deadline")
	require.Greater(t, deadline, startedAt.Add(29*time.Second))
	require.LessOrEqual(t, deadline, startedAt.Add(31*time.Second))
	require.Empty(t, recorder.shutdownContextErrors)
}

func TestNewEnabledProviderReportsSetupExporterShutdownAndConnectionCloseErrors(t *testing.T) {
	t.Parallel()

	setupErr := errors.New("trace setup failed")
	metricShutdownErr := errors.New("metric shutdown failed")
	closeErr := errors.New("connection close failed")
	recorder := &exporterShutdownRecorder{
		metricShutdownErr: metricShutdownErr,
	}
	dependencies := recorder.dependencies("trace", setupErr, closeErr)

	provider, err := newEnabledProvider(context.Background(), "collector:4317", dependencies)

	require.Nil(t, provider)
	require.ErrorIs(t, err, setupErr)
	require.ErrorIs(t, err, metricShutdownErr)
	require.ErrorIs(t, err, closeErr)
	require.Equal(t, []string{"shutdown metric", "close connection"}, recorder.events)
}

func TestNewEnabledProviderLeavesExporterShutdownToProviderCleanup(t *testing.T) {
	t.Parallel()

	recorder := &exporterShutdownRecorder{}
	dependencies := recorder.dependencies("", nil, nil)

	provider, err := newEnabledProvider(context.Background(), "collector:4317", dependencies)

	require.NoError(t, err)
	require.Empty(t, recorder.events)

	provider.Cleanup()

	require.Equal(
		t,
		[]string{"shutdown metric", "shutdown trace", "close connection"},
		recorder.events,
	)
}

func failingProviderDependencies(
	failureStage string,
	setupErr error,
	closeConnection func() error,
) providerDependencies {
	failAt := func(stage string) error {
		if failureStage == stage {
			return setupErr
		}
		return nil
	}

	return providerDependencies{
		openConnection: func(string) (*grpc.ClientConn, func() error, error) {
			return nil, closeConnection, nil
		},
		createResource: func(context.Context) (*resource.Resource, error) {
			return resource.Empty(), failAt("resource")
		},
		createMetric: func(context.Context, *grpc.ClientConn) (sdkmetric.Exporter, error) {
			if err := failAt("metric"); err != nil {
				return nil, err
			}
			return &recordingMetricExporter{
				shutdown: func(context.Context) error { return nil },
			}, nil
		},
		createTrace: func(context.Context, *grpc.ClientConn) (sdktrace.SpanExporter, error) {
			return nil, failAt("trace")
		},
		registerProviders: func(*sdkmetric.MeterProvider, *sdktrace.TracerProvider) {},
	}
}

type exporterShutdownRecorder struct {
	events                []string
	shutdownDeadlines     []time.Time
	shutdownContextErrors []error
	metricShutdownErr     error
}

func (r *exporterShutdownRecorder) dependencies(
	failureStage string,
	setupErr error,
	closeErr error,
) providerDependencies {
	failAt := func(stage string) error {
		if failureStage == stage {
			return setupErr
		}
		return nil
	}

	return providerDependencies{
		openConnection: func(string) (*grpc.ClientConn, func() error, error) {
			return nil, func() error {
				r.events = append(r.events, "close connection")
				return closeErr
			}, nil
		},
		createResource: func(context.Context) (*resource.Resource, error) {
			return resource.Empty(), failAt("resource")
		},
		createMetric: func(context.Context, *grpc.ClientConn) (sdkmetric.Exporter, error) {
			if err := failAt("metric"); err != nil {
				return nil, err
			}
			return &recordingMetricExporter{shutdown: func(ctx context.Context) error {
				r.recordShutdown(ctx, "metric")
				return r.metricShutdownErr
			}}, nil
		},
		createTrace: func(context.Context, *grpc.ClientConn) (sdktrace.SpanExporter, error) {
			if err := failAt("trace"); err != nil {
				return nil, err
			}
			return &recordingTraceExporter{shutdown: func(ctx context.Context) error {
				r.recordShutdown(ctx, "trace")
				return nil
			}}, nil
		},
		registerProviders: func(*sdkmetric.MeterProvider, *sdktrace.TracerProvider) {},
	}
}

func (r *exporterShutdownRecorder) recordShutdown(ctx context.Context, exporter string) {
	r.events = append(r.events, "shutdown "+exporter)
	deadline, _ := ctx.Deadline()
	r.shutdownDeadlines = append(r.shutdownDeadlines, deadline)
	if err := ctx.Err(); err != nil {
		r.shutdownContextErrors = append(r.shutdownContextErrors, err)
	}
}

type recordingMetricExporter struct {
	shutdown func(context.Context) error
}

func (*recordingMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

func (*recordingMetricExporter) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(kind)
}

func (*recordingMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error {
	return nil
}

func (*recordingMetricExporter) ForceFlush(context.Context) error {
	return nil
}

func (e *recordingMetricExporter) Shutdown(ctx context.Context) error {
	return e.shutdown(ctx)
}

type recordingTraceExporter struct {
	shutdown func(context.Context) error
}

func (*recordingTraceExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	return nil
}

func (e *recordingTraceExporter) Shutdown(ctx context.Context) error {
	return e.shutdown(ctx)
}
