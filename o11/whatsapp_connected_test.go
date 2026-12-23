package o11

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// Alerts query the metric by its exported name, so this goes through the
// Prometheus exporter instead of reading the OTel instrument directly.
func TestRegisterWhatsAppConnected(t *testing.T) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprom.New(otelprom.WithRegisterer(registry))
	if err != nil {
		t.Fatalf("creating exporter: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	t.Cleanup(func() { _ = mp.Shutdown(t.Context()) })

	connected := false
	if err := RegisterWhatsAppConnected(mp, func() bool { return connected }); err != nil {
		t.Fatalf("registering gauge: %v", err)
	}

	tests := []struct {
		name      string
		connected bool
		want      float64
	}{
		{"disconnected", false, 0},
		{"connected", true, 1},
		{"disconnected again", false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			connected = tt.connected
			families, err := registry.Gather()
			if err != nil {
				t.Fatalf("gathering metrics: %v", err)
			}
			for _, family := range families {
				if family.GetName() != "whatsapp_connected" {
					continue
				}
				if got := family.GetMetric()[0].GetGauge().GetValue(); got != tt.want {
					t.Errorf("whatsapp_connected = %v, want %v", got, tt.want)
				}
				return
			}
			t.Fatal("whatsapp_connected was not exported")
		})
	}
}
