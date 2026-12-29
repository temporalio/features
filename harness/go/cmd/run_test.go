package cmd

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestFeatureSummaryWriteOnReturn(t *testing.T) {
	failure := errors.New("feature panic")
	for _, tt := range []struct {
		name  string
		write bool
		panic error
		want  string
	}{
		{"pass", true, nil, `{"name":"test/feature","outcome":"PASSED","message":""}` + "\n"},
		{"panic", true, failure, `{"name":"test/feature","outcome":"FAILED","message":"feature panic"}` + "\n"},
		{"panic without summary", false, failure, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			var summary io.Writer
			if tt.write {
				summary = &out
			}
			entry := featureSummaryEntry{Name: "test/feature", Outcome: FeaturePassed}
			gotPanic := func() (p any) {
				defer func() { p = recover() }()
				func() {
					defer entry.writeOnReturn(summary)
					if tt.panic != nil {
						panic(tt.panic)
					}
				}()
				return nil
			}()
			if gotPanic != tt.panic {
				t.Fatalf("recovered panic = %v, want %v", gotPanic, tt.panic)
			}
			if got := out.String(); got != tt.want {
				t.Errorf("summary = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunToArgsAndFromArgsRoundTrip(t *testing.T) {
	run := Run{Features: []RunFeature{
		{Dir: "activity/basic", TaskQueue: "tq-basic"},
		{Dir: "nexus/sync_success", TaskQueue: "tq-nexus", NexusEndpoint: "endpoint-name"},
	}}

	args := run.ToArgs()
	var got Run
	if err := got.FromArgs(args); err != nil {
		t.Fatal(err)
	}
	if len(got.Features) != len(run.Features) {
		t.Fatalf("got %d features, want %d", len(got.Features), len(run.Features))
	}
	for i, want := range run.Features {
		if !reflect.DeepEqual(got.Features[i], want) {
			t.Fatalf("feature %d = %+v, want %+v; args=%v", i, got.Features[i], want, args)
		}
	}
}

func TestRunFeatureConfigValidateRunVariants(t *testing.T) {
	tests := []struct {
		name    string
		config  RunFeatureConfig
		wantErr bool
	}{
		{
			name: "valid",
			config: RunFeatureConfig{RunVariants: []RunVariantConfig{
				{Name: "enabled"},
				{Name: "disabled_1"},
			}},
		},
		{
			name: "empty name",
			config: RunFeatureConfig{RunVariants: []RunVariantConfig{
				{Name: ""},
			}},
			wantErr: true,
		},
		{
			name: "duplicate name",
			config: RunFeatureConfig{RunVariants: []RunVariantConfig{
				{Name: "enabled"},
				{Name: "enabled"},
			}},
			wantErr: true,
		},
		{
			name: "punctuation allowed",
			config: RunFeatureConfig{RunVariants: []RunVariantConfig{
				{Name: "enabled/invalid"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
