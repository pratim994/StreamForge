package tracing

import (
	"context"
	"testing"
)

func TestConfigureWithOptionalExporterUnset(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := Configure(context.Background(), "streamforge-test")
	if err != nil {
		t.Fatal(err)
	}
	if err = shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
