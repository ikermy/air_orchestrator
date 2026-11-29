package web

import (
	"testing"

	"github.com/ikermy/air-common/v2/pkg/comdom"
)

func TestNormalizeRealtimeForProvider(t *testing.T) {
	elevenLabs := comdom.ProviderElevenLabs

	t.Run("text-only provider drops frontend default realtime", func(t *testing.T) {
		data := &comdom.UniversalModelData{Realtime: true}
		normalizeRealtimeForProvider(comdom.ProviderDeepSeek, data)
		if data.Realtime {
			t.Fatal("deepseek realtime must be disabled")
		}
	})

	t.Run("elevenlabs cascade keeps realtime", func(t *testing.T) {
		data := &comdom.UniversalModelData{
			Realtime: true,
			Voice:    &comdom.VoiceConfig{RealtimeBackend: &elevenLabs},
		}
		normalizeRealtimeForProvider(comdom.ProviderDeepSeek, data)
		if !data.Realtime {
			t.Fatal("deepseek realtime must stay enabled for elevenlabs cascade")
		}
	})

	t.Run("native realtime provider unchanged", func(t *testing.T) {
		data := &comdom.UniversalModelData{Realtime: true}
		normalizeRealtimeForProvider(comdom.ProviderOpenAI, data)
		if !data.Realtime {
			t.Fatal("openai realtime must stay enabled")
		}
	})

	t.Run("disabled realtime unchanged", func(t *testing.T) {
		data := &comdom.UniversalModelData{Realtime: false}
		normalizeRealtimeForProvider(comdom.ProviderDeepSeek, data)
		if data.Realtime {
			t.Fatal("realtime must stay disabled")
		}
	})
}
