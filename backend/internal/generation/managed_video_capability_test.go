package generation

import (
	"testing"

	"infinite-canvas/backend/internal/beeftv"
	"infinite-canvas/backend/internal/modelcatalog"
)

func TestManagedVideoOnlySendsControlsDeclaredByServer(t *testing.T) {
	version := "server-v2"
	durationSupported := false
	profile := modelcatalog.DefaultModelCapabilityConfigForModel("openai-videos", "unseen-model").Video
	profile.Ratios, profile.Resolutions = nil, nil
	profile.DurationSupported = &durationSupported
	profile.GenerateAudio.Supported, profile.Watermark.Supported, profile.Draft.Supported = false, false, false
	input := Input{Config: Config{Model: "seedance-2.5", VideoCapabilitiesVersion: &version, VideoSeconds: "8", Size: "16:9", VQuality: "1080p", VideoGenerateAudio: "true", VideoWatermark: "true", VideoDraft: "true"}, VideoCapability: profile}
	got := managedLegacyVideoInput(input)
	if got.GenerateAudio != nil || got.Watermark != nil || got.Draft != nil || got.Seconds != "" || got.AspectRatio != "" || got.Resolution != "" {
		t.Fatal("stale client settings restored unsupported server controls")
	}
	profile.GenerateAudio.Supported, profile.Watermark.Supported, profile.Draft.Supported = true, true, true
	input.Config.VideoGenerateAudio, input.Config.VideoWatermark, input.Config.VideoDraft = "false", "false", "true"
	got = managedLegacyVideoInput(input)
	if got.GenerateAudio == nil || *got.GenerateAudio || got.Watermark == nil || *got.Watermark || got.Draft == nil || !*got.Draft || got.Resolution != "480p" {
		t.Fatal("explicit false/draft settings were discarded")
	}
	if taskInputFromCanvas(input).Config.VideoCapabilitiesVersion == nil {
		t.Fatal("generation validator lost the server capability version")
	}
}

func TestApplyManagedVideoTaskTypeConstraintsForcesAdaptiveForFrameRoles(t *testing.T) {
	var ref beeftv.LocalMediaReference
	ref.Kind = "image"
	ref.Role = "first_frame"
	refs := []beeftv.LocalMediaReference{ref}
	for _, model := range []string{"doubao-seedance-2.5", "doubao-seedance-2.5-flash"} {
		for _, profile := range []*modelcatalog.VideoCapabilityConfig{nil, {TaskTypeConstraints: false}} {
			options := map[string]any{"aspect_ratio": "16:9"}
			applyManagedVideoTaskTypeConstraints(model, profile, "image_to_video", refs, options)
			if options["aspect_ratio"] != "adaptive" {
				t.Fatalf("expected aspect_ratio=adaptive for %s, got %v", model, options["aspect_ratio"])
			}
		}
	}
	for _, profile := range []*modelcatalog.VideoCapabilityConfig{nil, {TaskTypeConstraints: false}} {
		options := map[string]any{"aspect_ratio": "16:9"}
		applyManagedVideoTaskTypeConstraints("wan3.0-video", profile, "image_to_video", refs, options)
		if options["aspect_ratio"] != "16:9" {
			t.Fatalf("expected wan3.0-video without TaskTypeConstraints to keep 16:9, got %v", options["aspect_ratio"])
		}
	}
	constrainedOptions := map[string]any{"aspect_ratio": "16:9"}
	applyManagedVideoTaskTypeConstraints("wan3.0-video", &modelcatalog.VideoCapabilityConfig{TaskTypeConstraints: true}, "image_to_video", refs, constrainedOptions)
	if constrainedOptions["aspect_ratio"] != "adaptive" {
		t.Fatalf("expected wan3.0-video with TaskTypeConstraints=true to use adaptive, got %v", constrainedOptions["aspect_ratio"])
	}
	refOptions := map[string]any{"aspect_ratio": "16:9"}
	applyManagedVideoTaskTypeConstraints("doubao-seedance-2.5", &modelcatalog.VideoCapabilityConfig{TaskTypeConstraints: false}, "reference_to_video", refs, refOptions)
	if refOptions["aspect_ratio"] != "16:9" {
		t.Fatalf("expected reference_to_video without TaskTypeConstraints to keep 16:9, got %v", refOptions["aspect_ratio"])
	}
}
