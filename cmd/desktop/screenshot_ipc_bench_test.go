//go:build darwin && screenshotbench

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

// 此显式启用的基准使用独立可执行文件，让 App.Run 留在主线程。
// 不调用 runDesktop、打开工作区或截屏；生产构建和普通测试均不注册诊断方法。
// 从仓库根目录运行：
//
//	export PATH="$HOME/.bun/bin:$PATH"
//	sh tools/run.sh screenshot-ipc sh -eu -c '
//	  go test -c -tags screenshotbench -o "$SPOOL_RUN_ROOT/screenshot-ipc" ./cmd/desktop
//	  SPOOL_SCREENSHOT_IPC_BENCH=1 "$SPOOL_RUN_ROOT/screenshot-ipc"
//	'
//
// SPOOL_SCREENSHOT_IPC_ITERATIONS 默认测量 11 轮，另加 2 轮预热。
// 可设置 SPOOL_SCREENSHOT_IPC_REPORT，将仅含合成数值的 JSON 保存到已建好的诊断目录。
func TestMain(m *testing.M) {
	if os.Getenv("SPOOL_SCREENSHOT_IPC_BENCH") != "1" {
		os.Exit(m.Run())
	}
	if err := runScreenshotIPCBench(); err != nil {
		fmt.Fprintln(os.Stderr, "screenshot IPC benchmark:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

const screenshotBenchToken = "synthetic-screenshot-ipc-only"
const screenshotBenchMaxEncoded = (4*1024*1024 + 2) / 3 * 4

type screenshotBenchService struct{ stage *desktopScreenshot }

func (s *screenshotBenchService) Noop(ctx context.Context, token, encoded string) (int, error) {
	if mygo.CallerPage(ctx) == nil || token != screenshotBenchToken || len(encoded) > screenshotBenchMaxEncoded {
		return 0, errors.New("invalid synthetic payload")
	}
	return len(encoded), nil
}

// Source 有界收集 base64，再调用生产 Stage，只比较传输方式的变化。
// 此路径仍完整拼接字符串，没有实现流式 PNG 解码。
func (s *screenshotBenchService) Source(ctx context.Context, token string, source *mygo.Source[string], discard bool) (int, error) {
	var data strings.Builder
	total := 0
	for {
		chunk, err := source.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		total += len(chunk)
		if total > screenshotBenchMaxEncoded {
			return 0, errors.New("synthetic payload exceeds limit")
		}
		if !discard {
			data.WriteString(chunk)
		}
	}
	if discard {
		return s.Noop(ctx, token, "")
	}
	return total, s.stage.Stage(ctx, token, data.String())
}

// Decode 使用同一合成图测量现有 base64 解码和完整 PNG 校验，排除 UI 调度。
// 此独立参照值不能作为桥接耗时。
func (s *screenshotBenchService) Decode(encoded string, width, height int) (float64, error) {
	start := time.Now()
	_, err := decodeScreenshotExport(encoded, width, height)
	return float64(time.Since(start)) / float64(time.Millisecond), err
}

type screenshotBenchTiming struct {
	JSMS       float64 `json:"js_ms"`
	JSONMS     float64 `json:"json_stringify_ms"`
	JSONChars  int     `json:"json_chars"`
	MaxJSON    int     `json:"max_json_chars"`
	GoMS       float64 `json:"go_method_ms"`
	EvalWallMS float64 `json:"eval_wall_ms"`
}

type screenshotBenchSample struct {
	Name       string                             `json:"name"`
	Width      int                                `json:"width"`
	Height     int                                `json:"height"`
	PNGBytes   int                                `json:"png_bytes"`
	Base64     int                                `json:"base64_chars"`
	GenerateMS float64                            `json:"generate_ms"`
	DecodeMS   []float64                          `json:"go_decode_png_ms"`
	Phases     map[string][]screenshotBenchTiming `json:"phases"`
}

func runScreenshotIPCBench() error {
	if os.Getenv("MYGO_GENERATE") != "" {
		return errors.New("benchmark is unavailable during MYGO_GENERATE")
	}
	run := os.Getenv("SPOOL_RUN_ROOT")
	if run == "" || !filepath.IsAbs(run) || filepath.Clean(os.TempDir()) != filepath.Join(run, "tmp") {
		return errors.New("run with sh tools/run.sh; TMPDIR must be its owned tmp directory")
	}
	iterations := 11
	if raw := os.Getenv("SPOOL_SCREENSHOT_IPC_ITERATIONS"); raw != "" {
		var err error
		iterations, err = strconv.Atoi(raw)
		if err != nil || iterations < 3 || iterations > 100 {
			return errors.New("SPOOL_SCREENSHOT_IPC_ITERATIONS must be 3..100")
		}
	}
	if err := os.Setenv("SPOOL_HOME", filepath.Join(run, "unused-spool-home")); err != nil {
		return err
	}
	mygo.App.SetName("Spool Synthetic Screenshot IPC")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	for name, dir := range map[mygo.PathName]string{
		mygo.PathUserData: "native", mygo.PathCache: "cache", mygo.PathLogs: "logs",
	} {
		path := filepath.Join(run, dir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return err
		}
		mygo.App.SetPath(name, path)
	}
	// 仅提供自有空页，不加载生产前端或存储。
	if err := mygo.Protocol.HandleFunc("mygo", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "app" || r.URL.Path != "/screenshot.html" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html><title>Synthetic screenshot IPC</title>")
	}); err != nil {
		return err
	}
	p := &panel{}
	stage := &desktopScreenshot{panel: p}
	mygo.BindAs("DesktopScreenshot", stage)
	mygo.BindAs("ScreenshotBench", &screenshotBenchService{stage: stage})
	methodTimes := make(chan float64, 1)
	mygo.Intercept(func(ctx context.Context, call mygo.CallInfo, next func(context.Context) (any, error)) (any, error) {
		start := time.Now()
		result, err := next(ctx)
		if call.Method == "DesktopScreenshot.Stage" || call.Method == "ScreenshotBench.Noop" || call.Method == "ScreenshotBench.Source" {
			methodTimes <- float64(time.Since(start)) / float64(time.Millisecond)
		}
		return result, err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// 应用关闭、超时或初始化失败均先取消，再等待测量协程退出。
	ready := make(chan struct{}, 1)
	workerDone := make(chan struct{})
	var workerErr error
	go func() {
		defer close(workerDone)
		defer mygo.App.Quit()
		select {
		case <-ctx.Done():
			workerErr = ctx.Err()
		case <-ready:
			workerErr = measureScreenshotIPC(ctx, p, methodTimes, iterations)
		}
	}()
	mygo.App.OnQuit(cancel)
	mygo.App.WhenReady(func() {
		p.window = mygo.NewWindow(mygo.WindowOptions{
			Title: "Synthetic screenshot IPC", Width: 320, Height: 200, Hidden: true,
			Page: mygo.PageOptions{Session: mygo.NewEphemeralSession(), DevTools: mygo.DevToolsDisabled, BackgroundThrottling: mygo.ThrottlingOff},
		})
		page := p.window.Page()
		p.screenshotEditor = &screenshotEditorSession{
			ctx: ctx, token: screenshotBenchToken,
			pages: map[*mygo.Page]*screenshotExport{page: {}},
		}
		page.OnDOMReady(func() {
			select {
			case ready <- struct{}{}:
			default:
			}
		})
		if err := page.LoadURL(screenshotPageURL); err != nil {
			cancel()
		}
	})
	runErr := mygo.App.Run()
	cancel()
	<-workerDone
	if runErr != nil {
		return runErr
	}
	return workerErr
}

func measureScreenshotIPC(ctx context.Context, p *panel, methodTimes <-chan float64, iterations int) error {
	page := p.window.Page()
	if _, err := page.EvalContext(ctx, screenshotBenchJS); err != nil {
		return err
	}
	var samples []screenshotBenchSample
	for _, spec := range []struct {
		name          string
		width, height int
		noise         bool
	}{
		{"crop", 640, 360, false},
		{"1080p", 1920, 1080, false},
		{"near-4MiB", 1170, 895, true},
	} {
		var sample screenshotBenchSample
		value, err := page.EvalContext(ctx, fmt.Sprintf("return await screenshotBenchGenerate(%q,%d,%d,%t)", spec.name, spec.width, spec.height, spec.noise))
		if err != nil {
			return fmt.Errorf("generate %s: %w", spec.name, err)
		}
		wire, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(wire, &sample); err != nil {
			return err
		}
		if sample.PNGBytes <= 0 || sample.PNGBytes > 4*1024*1024 || (spec.noise && sample.PNGBytes < 3900*1024) {
			return fmt.Errorf("unexpected synthetic PNG size: %+v", sample)
		}
		updated := make(chan struct{})
		p.window.Update(func() {
			export := p.screenshotEditor.pages[page]
			export.width, export.height, export.data = sample.Width, sample.Height, nil
			close(updated)
		})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-updated:
		}
		sample.Phases = map[string][]screenshotBenchTiming{}
		phases := []string{"noop", "stage", "source-discard-256k", "source-stage-256k"}
		for round := -2; round < iterations; round++ {
			// 轮换执行顺序，分散 GC、预热和调度的影响。
			for i := range phases {
				phase := phases[(i+round+2)%len(phases)]
				start := time.Now()
				value, err := page.EvalContext(ctx, fmt.Sprintf("return await screenshotBenchMeasure(%q,%q)", phase, screenshotBenchToken))
				wall := float64(time.Since(start)) / float64(time.Millisecond)
				if err != nil {
					return fmt.Errorf("%s %s round %d: %w", spec.name, phase, round, err)
				}
				var timing screenshotBenchTiming
				wire, err := json.Marshal(value)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(wire, &timing); err != nil {
					return err
				}
				select {
				case timing.GoMS = <-methodTimes:
				case <-ctx.Done():
					return ctx.Err()
				}
				timing.EvalWallMS = wall
				if round >= 0 {
					sample.Phases[phase] = append(sample.Phases[phase], timing)
				}
			}
			value, err := page.EvalContext(ctx, "return await mygo.call('ScreenshotBench.Decode', screenshotBenchPayload, screenshotBenchWidth, screenshotBenchHeight)")
			if err != nil {
				return err
			}
			if round >= 0 {
				sample.DecodeMS = append(sample.DecodeMS, value.(float64))
			}
		}
		// 确认 Stage 已提交完整 PNG，随后释放图像数据。
		checked := make(chan bool, 1)
		p.window.Update(func() {
			export := p.screenshotEditor.pages[page]
			checked <- len(export.data) == sample.PNGBytes
			export.data = nil
		})
		select {
		case ok := <-checked:
			if !ok {
				return errors.New("Stage did not commit the synthetic PNG")
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		samples = append(samples, sample)
		fmt.Fprintf(os.Stderr, "measured %s: PNG=%d B base64=%d chars rounds=%d\n", sample.Name, sample.PNGBytes, sample.Base64, iterations)
	}
	report := struct {
		MyGo, Platform, Go string
		Iterations         int
		Samples            []screenshotBenchSample
	}{mygo.Version, runtime.GOOS + "/" + runtime.GOARCH, runtime.Version(), iterations, samples}
	wire, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if path := os.Getenv("SPOOL_SCREENSHOT_IPC_REPORT"); path != "" {
		if err := os.WriteFile(path, append(wire, '\n'), 0o600); err != nil {
			return err
		}
	}
	fmt.Println(string(wire))
	return nil
}

// Canvas PNG + FileReader 沿用 screenshotPNG 的导出机制，生成与编码不计入传输耗时。
// 近上限样本的噪声包含 alpha，确保数据来自高熵像素，而不是人为填充 PNG。
// 临时包装 JSON.stringify，计时真实桥接的序列化调用；每次结束后恢复原函数。
// 返回值只包含合成尺寸和耗时，不包含图像或 base64。
const screenshotBenchJS = `
window.screenshotBenchGenerate = async (name, width, height, noise) => {
  const started = performance.now();
  const canvas = document.createElement('canvas');
  canvas.width = width; canvas.height = height;
  const context = canvas.getContext('2d');
  const image = context.createImageData(width, height);
  let seed = 0x12345678;
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
    const i = (y * width + x) * 4;
    if (noise) {
      for (let c = 0; c < 4; c++) {
        seed ^= seed << 13; seed ^= seed >>> 17; seed ^= seed << 5;
        image.data[i+c] = seed & 255;
      }
    } else {
      image.data[i] = (x / 16) & 255; image.data[i+1] = (y / 16) & 255;
      image.data[i+2] = ((x / 64) + (y / 32)) & 255; image.data[i+3] = 255;
    }
  }
  context.putImageData(image, 0, 0);
  const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
  if (!blob || blob.size > 4*1024*1024) throw Error('synthetic PNG exceeds Stage limit');
  window.screenshotBenchPayload = await new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(',')[1]);
    reader.onerror = () => reject(Error('synthetic PNG read failed'));
    reader.readAsDataURL(blob);
  });
  window.screenshotBenchWidth = width; window.screenshotBenchHeight = height;
  return {name, width, height, png_bytes:blob.size, base64_chars:screenshotBenchPayload.length, generate_ms:performance.now()-started};
};
window.screenshotBenchMeasure = async (phase, token) => {
  const stringify = JSON.stringify;
  let jsonMS = 0, chars = 0, maxJSON = 0;
  JSON.stringify = function(...args) {
    const start = performance.now();
    const text = Reflect.apply(stringify, this, args);
    jsonMS += performance.now() - start;
    if (typeof text === 'string') { chars += text.length; maxJSON = Math.max(maxJSON, text.length); }
    return text;
  };
  const start = performance.now();
  try {
    if (phase === 'noop') await mygo.call('ScreenshotBench.Noop', token, screenshotBenchPayload);
    else if (phase === 'stage') await mygo.call('DesktopScreenshot.Stage', token, screenshotBenchPayload);
    else {
      const source = mygo.source();
      const done = mygo.call('ScreenshotBench.Source', token, source, phase.includes('discard'));
      // 立即订阅拒绝，随后通过 await 继续传播错误。
      done.catch(() => {});
      const size = 256*1024;
      try {
        for (let i = 0; i < screenshotBenchPayload.length; i += size)
          await source.send(screenshotBenchPayload.slice(i, i+size));
      } finally { source.close(); }
      await done;
    }
    return {js_ms:performance.now()-start, json_stringify_ms:jsonMS, json_chars:chars, max_json_chars:maxJSON};
  } finally { JSON.stringify = stringify; }
};
return {platform:mygo.platform, userAgent:navigator.userAgent};
`
