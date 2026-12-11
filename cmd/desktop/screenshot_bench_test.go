package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"math/rand/v2"
	"testing"
)

// 合成图的构造和编码都在计时外；近上限样本使用不透明噪声，其他样本模拟低熵桌面。
func BenchmarkScreenshotExport(b *testing.B) {
	for _, sample := range []struct {
		name          string
		width, height int
		noise         bool
	}{
		{"crop", 640, 360, false},
		{"1080p", 1920, 1080, false},
		{"4k", 3840, 2160, false},
		{"near-limit", 1320, 1000, true},
	} {
		b.Run(sample.name, func(b *testing.B) {
			img := image.NewNRGBA(image.Rect(0, 0, sample.width, sample.height))
			random := rand.New(rand.NewPCG(1, 2))
			for y := 0; y < sample.height; y++ {
				for x := 0; x < sample.width; x++ {
					i := y*img.Stride + x*4
					if sample.noise {
						n := random.Uint32()
						img.Pix[i], img.Pix[i+1], img.Pix[i+2] = byte(n), byte(n>>8), byte(n>>16)
					} else {
						img.Pix[i], img.Pix[i+1], img.Pix[i+2] = byte(x/16), byte(y/16), byte((x/64+y/32)%256)
					}
					img.Pix[i+3] = 255
				}
			}
			var buffer bytes.Buffer
			if err := png.Encode(&buffer, img); err != nil {
				b.Fatal(err)
			}
			data := buffer.Bytes()
			if sample.noise && len(data) < 15*1024*1024/4 {
				b.Fatalf("near-limit PNG is too small: %d bytes", len(data))
			}
			encoded := base64.StdEncoding.EncodeToString(data)
			if _, err := decodeScreenshotExport(encoded, sample.width, sample.height); err != nil {
				b.Fatal(err)
			}
			for _, phase := range []struct {
				name string
				run  func() error
			}{
				{"base64", func() error { _, err := base64.StdEncoding.Strict().DecodeString(encoded); return err }},
				{"png-config", func() error { _, err := png.DecodeConfig(bytes.NewReader(data)); return err }},
				{"png-full", func() error { _, err := png.Decode(bytes.NewReader(data)); return err }},
				{"json-roundtrip", func() error {
					// 仅衡量 JSON 字符串复制，真实原生 IPC 需另测，不能由此推算。
					envelope := struct {
						Method string   `json:"method"`
						Args   []string `json:"args"`
					}{"DesktopScreenshot.Stage", []string{"synthetic-token", encoded}}
					wire, err := json.Marshal(envelope)
					if err != nil {
						return err
					}
					return json.Unmarshal(wire, &envelope)
				}},
				{"export", func() error { _, err := decodeScreenshotExport(encoded, sample.width, sample.height); return err }},
			} {
				b.Run(phase.name, func(b *testing.B) {
					b.ReportAllocs()
					b.SetBytes(int64(len(data)))
					for b.Loop() {
						if err := phase.run(); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportMetric(float64(len(data)), "png-B")
					b.ReportMetric(float64(len(encoded)), "base64-B")
				})
			}
		})
	}
}
