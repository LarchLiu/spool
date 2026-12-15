package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExecuteCalls(t *testing.T) {
	t.Parallel()
	var names []string
	var received []json.RawMessage
	result, err := Execute(t.Context(), `
		const [first, second] = await Promise.all([
			api.call("first", { name: "雪", list: [null, false, 4] }), api.call("second")
		]);
		return { first, second, final: await api.call("third", first) };
	`, func(_ context.Context, name string, args json.RawMessage) (any, error) {
		names = append(names, name)
		received = append(received, args)
		switch name {
		case "first":
			return map[string]int{"count": 2}, nil
		case "second":
			return json.RawMessage(`"second"`), nil
		case "third":
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected name %q", name)
		}
	})
	if err != nil || string(result) != `{"first":{"count":2},"second":"second","final":null}` {
		t.Fatalf("result = %s, err = %v", result, err)
	}
	if !reflect.DeepEqual(names, []string{"first", "second", "third"}) {
		t.Fatalf("calls = %q", names)
	}
	want := []string{`{"name":"雪","list":[null,false,4]}`, `{}`, `{"count":2}`}
	for i, args := range received {
		if string(args) != want[i] {
			t.Errorf("call %d args = %s, want %s", i, args, want[i])
		}
	}
}

func TestExecuteIsolation(t *testing.T) {
	t.Parallel()
	result, err := Execute(t.Context(), `
		const globals = [typeof process, typeof require, typeof std, typeof os,
			typeof scriptArgs, typeof fetch, typeof WebSocket, typeof setTimeout, typeof console];
		const modules = [];
		for (const name of ["std", "os", "qjs:std", "qjs:os", "./anything.js"]) {
			modules.push(await import(name).then(() => true, () => false));
		}
		globalThis.example = 42;
		return { denied: globals.every(g => g === "undefined"), modules };
	`, nil)
	if err != nil || string(result) != `{"denied":true,"modules":[false,false,false,false,false]}` {
		t.Fatalf("result = %s, err = %v", result, err)
	}
	result, err = Execute(t.Context(), `return typeof globalThis.example;`, nil)
	if err != nil || string(result) != `"undefined"` {
		t.Fatalf("second run result = %s, err = %v", result, err)
	}
}

// 数据语义测试保留真实 guest 和完整字节边界，但不以 race 下的解释器速度作为断言。
// 资源限制测试仍使用 Execute 的生产预算。
func jsonGuestBudget(t *testing.T) time.Duration {
	t.Helper()
	budget := 30 * time.Second
	if deadline, ok := t.Deadline(); ok {
		budget = min(budget, time.Until(deadline))
	}
	return budget
}

func TestExecuteJSONAndErrors(t *testing.T) {
	for _, tc := range []struct{ name, code, result, failure string }{
		{"missing return", "", "null", ""},
		{"scalar result", `return Promise.resolve(42);`, "42", ""},
		{"strict", `return this === undefined;`, "true", ""},
		{"explicit rejection", `throw new Error("test error");`, "", "test error"},
		{"invalid source", `return }`, "", "SyntaxError"},
		{"invalid UTF-8", "\xff", "", "UTF-8"},
		{"oversize source", strings.Repeat(" ", maxSource+1), "", "source exceeds"},
		{"oversize result", fmt.Sprintf(`return "a".repeat(%d);`, maxResult-1), "", "result exceeds"},
		{"maximum result", fmt.Sprintf(`return "a".repeat(%d);`, maxResult-2), `"` + strings.Repeat("a", maxResult-2) + `"`, ""},
		{"pending", `await new Promise(() => {});`, "", "unresolved promise"},
		{"cyclic result", `const obj = {}; obj.cycle = obj; return obj;`, "", "circular"},
		{"invalid result", `return 1n;`, "", "bigint"},
		{"function result", `return () => 42;`, "", "JSON-serializable"},
		{"disabled callback", `try { await api.call("one"); } catch (e) { return e.message; }`, `"api.call is unavailable"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Test JSON semantics independently of interpreter speed under -race
			// and CI contention. Resource-limit tests use Execute's real budget.
			result, err := execute(t.Context(), tc.code, nil, jsonGuestBudget(t))
			if tc.failure != "" {
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.failure)) || result != nil {
					t.Fatalf("result length = %d, err = %v; want %q", len(result), err, tc.failure)
				}
			} else if err != nil || string(result) != tc.result {
				t.Fatalf("result length = %d, err = %v; want %d bytes", len(result), err, len(tc.result))
			}
		})
	}
}

func TestExecuteBridgeBounds(t *testing.T) {
	for _, tc := range []struct {
		name, code, want string
		calls            int
	}{
		{"name", `await api.call(5);`, "name must be a string", 0},
		{"null byte name", `await api.call("hello\0world");`, "invalid api.call name", 0},
		{"oversize name", `await api.call("n".repeat(129));`, "invalid api.call name", 0},
		{"oversize arguments", fmt.Sprintf(`await api.call("tool", "a".repeat(%d));`, maxMessage-1), "arguments exceed", 0},
		{"oversize response", `await api.call("large");`, "result exceeds", 1},
		{"invalid response", `await api.call("invalid");`, "must be JSON-serializable", 1},
		{"rejected response", `await api.call("fault");`, "callback error", 1},
		{"call count", `for (let i = 0; i <= 16; i++) { try { await api.call("once"); } catch (_) {} }`, "call limit", maxCalls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			// 大参数的编码边界独立于 race 下的解释器速度；真实时间预算由资源限制测试覆盖。
			_, err := execute(t.Context(), tc.code, func(_ context.Context, name string, _ json.RawMessage) (any, error) {
				calls++
				switch name {
				case "large":
					return strings.Repeat("a", maxMessage), nil
				case "invalid":
					return make(chan int), nil
				case "fault":
					return nil, errors.New("callback error")
				default:
					return nil, nil
				}
			}, jsonGuestBudget(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) || calls != tc.calls {
				t.Fatalf("err = %v, calls = %d; want %q and %d", err, calls, tc.want, tc.calls)
			}
		})
	}
}

func TestExecuteExpandedBridgeBudget(t *testing.T) {
	for _, test := range []struct {
		name, char string
		count      int
	}{
		{"previous-limit", "x", 96 << 10},
		{"maximum", "x", MaxCallBytes - 2},
		{"unicode", "密", (MaxCallBytes - 2) / 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := strings.Repeat(test.char, test.count)
			code := fmt.Sprintf(`const text = %q.repeat(%d); return await api.call("echo", text) === text;`, test.char, test.count)
			calls := 0
			result, err := execute(t.Context(), code, func(_ context.Context, name string, args json.RawMessage) (any, error) {
				calls++
				var received string
				if name != "echo" || json.Unmarshal(args, &received) != nil || received != text || len(args) > MaxCallBytes {
					return nil, fmt.Errorf("桥接参数被改变：%d 字节", len(args))
				}
				if test.name == "maximum" && len(args) != MaxCallBytes {
					return nil, fmt.Errorf("最大参数未达到编码上限：%d 字节", len(args))
				}
				return received, nil
			}, jsonGuestBudget(t))
			if err != nil || string(result) != "true" || calls != 1 {
				t.Fatalf("扩大后的参数/响应往返失败：%s，%d 次调用，%v", result, calls, err)
			}
		})
	}
}

func TestInvokeExpandedByteBounds(t *testing.T) {
	for _, size := range []int{MaxCallBytes - 2, MaxCallBytes - 1} {
		data, rejected, err := invoke(t.Context(), func(context.Context, string, json.RawMessage) (any, error) {
			return strings.Repeat("x", size), nil
		}, "response", json.RawMessage(`{}`))
		if err != nil || (size == MaxCallBytes-2 && (rejected != 0 || len(data) != MaxCallBytes)) || (size == MaxCallBytes-1 && (rejected != 1 || !strings.Contains(string(data), "256 KiB"))) {
			t.Fatalf("宿主编码边界错误：%d %d %v", len(data), rejected, err)
		}
	}
	data, rejected, err := invoke(t.Context(), func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New(strings.Repeat("x", MaxCallBytes+1))
	}, "error", json.RawMessage(`{}`))
	if err != nil || rejected != 1 || !strings.Contains(string(data), "256 KiB") {
		t.Fatalf("超长错误没有保持有界：%d %d %v", len(data), rejected, err)
	}
}

func TestExecuteResourceLimits(t *testing.T) {
	for _, tc := range []struct{ name, code, failure string }{
		{"stack", `function descend() { return 1 + descend(); } return descend();`, "stack"},
		{"heap", `return new Uint8Array(20 * 1024 * 1024).length;`, "out of memory"},
		{"timeout", `while (true) {}`, "time limit"},
		{"microtask loop", `const tick = () => Promise.resolve().then(tick); await tick();`, "time limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			_, err := Execute(ctx, tc.code, nil)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.failure) {
				t.Fatalf("error = %v, want %q", err, tc.failure)
			}
		})
	}
}

func TestExecuteParentDeadline(t *testing.T) {
	// Warm test covers cancellation in an active guest step, independently of
	// the initial module compilation.
	if _, err := Execute(t.Context(), `return null;`, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := Execute(ctx, `while (true) {}`, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("guest error = %v, want caller deadline", err)
	}

	ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	entered := false
	_, err = Execute(ctx, `await api.call("wait");`, func(got context.Context, _ string, _ json.RawMessage) (any, error) {
		entered = true
		if got != ctx {
			t.Error("callback did not receive the caller context")
		}
		<-got.Done()
		return nil, got.Err()
	})
	if !entered || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("callback entered = %t, error = %v; want caller deadline", entered, err)
	}
}

func TestExecuteCallbackWaitDoesNotUseGuestTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := Execute(ctx, `return await api.call("wait");`, func(got context.Context, _ string, _ json.RawMessage) (any, error) {
		timer := time.NewTimer(guestTime + 30*time.Millisecond)
		defer timer.Stop()
		// A separate execution can complete while the first is suspended.
		other, err := Execute(got, `return 42;`, nil)
		if err != nil || string(other) != "42" {
			return nil, fmt.Errorf("second execution = %s, %v", other, err)
		}
		select {
		case <-got.Done():
			return nil, got.Err()
		case <-timer.C:
			return true, nil
		}
	})
	if err != nil || string(result) != "true" {
		t.Fatalf("result = %s, err = %v", result, err)
	}
}
