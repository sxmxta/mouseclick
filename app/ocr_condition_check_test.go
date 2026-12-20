package app

import (
	"fmt"
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- 条件检查器与严格串行流程 ----------

func ocrTestImage(w, h int, variant int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	base := 40
	if variant%2 == 1 {
		base = 210
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Pix[y*img.Stride+x] = uint8(base + (x*7+y*3)%20)
		}
	}
	return img
}

func ocrTestBlankImage(w, h int, v uint8) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = v
	}
	return img
}

func ocrTestCondition(rules ...ocrConditionRule) ocrConditionConfig {
	return ocrConditionConfig{
		RetryDelayMs: ocrCondDefaultRetryDelayMs,
		Rules:        rules,
	}.normalized()
}

func ocrTestRegion() ocrRegion {
	return ocrRegion{ID: "r1", Name: "测试区", X: 10, Y: 20, W: 64, H: 32}
}

func ocrTestMatchRule() []ocrConditionRule {
	return []ocrConditionRule{{
		Attribute: "开天斩等级",
		Match:     ocrCondMatchExact,
		Op:        ocrCondOpGe,
		Value:     "127",
	}}
}

func ocrTestNoMatchRule() []ocrConditionRule {
	return []ocrConditionRule{{
		Attribute: "开天斩等级",
		Match:     ocrCondMatchExact,
		Op:        ocrCondOpGe,
		Value:     "999",
	}}
}

func ocrTestFrameLine() []OCRLine {
	return []OCRLine{{
		Text:  "开天斩等级：127",
		Score: 0.9,
		Box:   image.Rect(2, 2, 120, 24),
	}}
}

func ocrTestCaptureVariant(variant int, calls *int) ocrCaptureFunc {
	return func(x, y, w, h int32) (*image.Gray, error) {
		*calls++
		return ocrTestImage(int(w), int(h), variant), nil
	}
}

// ocrTestUseFastTiming 缩短等待画面变化/稳定的时序，避免单测真的等 5 秒。
func ocrTestUseFastTiming(ck *ocrConditionChecker) {
	ck.pollInterval = 2 * time.Millisecond
	ck.responseTimeout = 30 * time.Millisecond
	ck.cfg.RetryDelayMs = 8 // 稳定窗口 8ms
	ck.stableMax = 80 * time.Millisecond
}

func ocrCondWait(t *testing.T, d time.Duration, fn func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

func TestOCRConditionCheckFirstRun(t *testing.T) {
	captures, recognizes := 0, 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			return ocrTestFrameLine(), nil
		})

	res := ck.Check(nil)
	if res.Outcome != ocrCheckMatched {
		t.Fatalf("首帧命中应为 matched: %+v", res)
	}
	if captures != 1 || recognizes != 1 {
		t.Fatalf("首帧应截图一次、OCR 一次: capture=%d ocr=%d", captures, recognizes)
	}
	if !res.OCRUsed || res.CacheHit {
		t.Fatalf("首帧应为真实 OCR: %+v", res)
	}
	if ck.cache.len() != 1 || ck.last == nil || ck.lastKey == "" {
		t.Fatalf("首帧后应写入缓存和基线: len=%d last=%v key=%q", ck.cache.len(), ck.last != nil, ck.lastKey)
	}

	ck.reset()
	if ck.cache.len() != 0 || ck.last != nil || ck.lastKey != "" {
		t.Fatalf("reset 应清空缓存和基线")
	}
}

func TestOCRConditionCheckChangedImmediate(t *testing.T) {
	captures, recognizes := 0, 0
	variant := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestNoMatchRule()...), ocrTestRegion(),
		func(x, y, w, h int32) (*image.Gray, error) {
			captures++
			return ocrTestImage(int(w), int(h), variant), nil
		},
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			return ocrTestFrameLine(), nil
		})
	ocrTestUseFastTiming(ck)

	if res := ck.Check(nil); res.Outcome != ocrCheckContinue {
		t.Fatalf("首次应未满足并继续: %+v", res)
	}
	variant = 1
	res := ck.Check(nil)
	if res.Outcome != ocrCheckContinue || res.CacheHit || !res.OCRUsed {
		t.Fatalf("画面变化稳定后应重新 OCR: %+v", res)
	}
	if recognizes != 2 {
		t.Fatalf("变化后应再次 OCR: %d", recognizes)
	}
	if captures < 3 {
		t.Fatalf("变化后应至少再截一张确认稳定: %d", captures)
	}
}

func TestOCRConditionCheckNoChangeNoResponse(t *testing.T) {
	captures, recognizes := 0, 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestNoMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			return ocrTestFrameLine(), nil
		})
	ocrTestUseFastTiming(ck)

	if res := ck.Check(nil); res.Outcome != ocrCheckContinue {
		t.Fatalf("首次应未满足: %+v", res)
	}
	res := ck.Check(nil)
	if res.Outcome != ocrCheckNoResponse {
		t.Fatalf("画面一直不变应返回无响应: %+v", res)
	}
	if !strings.Contains(res.Reason, "无变化") {
		t.Fatalf("无响应原因不对: %q", res.Reason)
	}
	if recognizes != 1 {
		t.Fatalf("画面没变化不应重复 OCR: %d", recognizes)
	}
	if captures < 3 {
		t.Fatalf("应在超时前持续截图轮询: %d", captures)
	}
}

func TestOCRConditionCheckDelayedChange(t *testing.T) {
	captures, recognizes := 0, 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestNoMatchRule()...), ocrTestRegion(),
		func(x, y, w, h int32) (*image.Gray, error) {
			captures++
			v := 0
			if captures >= 4 {
				v = 1
			}
			return ocrTestImage(int(w), int(h), v), nil
		},
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			return ocrTestFrameLine(), nil
		})
	ocrTestUseFastTiming(ck)

	if res := ck.Check(nil); res.Outcome != ocrCheckContinue {
		t.Fatalf("首次应未满足: %+v", res)
	}
	res := ck.Check(nil)
	if res.Outcome != ocrCheckContinue || res.CacheHit || !res.OCRUsed {
		t.Fatalf("延迟变化稳定后应真实 OCR: %+v", res)
	}
	if recognizes != 2 {
		t.Fatalf("应识别两次: %d", recognizes)
	}
	if captures < 5 {
		t.Fatalf("应轮询到变化并确认稳定: %d", captures)
	}
}

func TestOCRConditionCheckEmptyOCRContinues(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) { return nil, nil })
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(nil)
	if res.Outcome != ocrCheckContinue || !res.EmptyOCR {
		t.Fatalf("OCR 空结果应视为未满足: %+v", res)
	}
}

func TestOCRConditionCheckOCRErrorFails(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) { return nil, fmt.Errorf("runtime boom") })
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(nil)
	if res.Outcome != ocrCheckFailed || res.Reason == "" {
		t.Fatalf("OCR 错误应停止: %+v", res)
	}
	if ck.last != nil || ck.cache.len() != 0 {
		t.Fatalf("OCR 错误不应更新基线或写缓存")
	}
}

func TestOCRConditionCheckCaptureRetryOnce(t *testing.T) {
	captures, recognizes := 0, 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		func(x, y, w, h int32) (*image.Gray, error) {
			captures++
			if captures == 1 {
				return nil, fmt.Errorf("first fail")
			}
			return ocrTestImage(int(w), int(h), 0), nil
		},
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			return ocrTestFrameLine(), nil
		})
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(nil)
	if res.Outcome != ocrCheckMatched {
		t.Fatalf("截图重试成功应继续识别: %+v", res)
	}
	if captures != 2 || recognizes != 1 {
		t.Fatalf("截图应重试一次: capture=%d ocr=%d", captures, recognizes)
	}
}

func TestOCRConditionCheckCaptureTwiceFails(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		func(x, y, w, h int32) (*image.Gray, error) {
			captures++
			return nil, fmt.Errorf("always fail")
		},
		func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(nil)
	if res.Outcome != ocrCheckFailed || res.Reason == "" {
		t.Fatalf("连续两次截图失败应停止: %+v", res)
	}
	if captures != 2 {
		t.Fatalf("截图失败应重试一次: %d", captures)
	}
	if !strings.Contains(res.Reason, "连续两次截图失败") {
		t.Fatalf("失败原因不对: %q", res.Reason)
	}
}

func TestOCRConditionCheckBlankFrameFails(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		func(x, y, w, h int32) (*image.Gray, error) {
			captures++
			return ocrTestBlankImage(int(w), int(h), 0), nil
		},
		func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(nil)
	if res.Outcome != ocrCheckFailed || !strings.Contains(res.Reason, "纯色帧") {
		t.Fatalf("纯色帧应判截图失败: %+v", res)
	}
	if captures != 2 {
		t.Fatalf("纯色帧应重试一次: %d", captures)
	}
}

func TestOCRConditionCheckCancelBeforeStart(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	calledSleep := 0
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { calledSleep++; return true }

	stop := make(chan struct{})
	close(stop)
	if res := ck.Check(stop); res.Outcome != ocrCheckCanceled {
		t.Fatalf("已停止时应直接取消: %+v", res)
	}
	if captures != 0 || calledSleep != 0 {
		t.Fatalf("取消后不应截图或等待: capture=%d sleep=%d", captures, calledSleep)
	}
}

func TestOCRConditionCheckCancelDuringOCR(t *testing.T) {
	captures, recognizes := 0, 0
	stop := make(chan struct{})
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) {
			recognizes++
			if recognizes == 1 {
				close(stop) // 模拟 OCR 返回时用户已经停止
			}
			return ocrTestFrameLine(), nil
		})
	ck.sleep = func(s <-chan struct{}, d time.Duration) bool { return true }

	res := ck.Check(stop)
	if res.Outcome != ocrCheckCanceled || !res.OCRUsed {
		t.Fatalf("OCR 返回后停止请求应生效且不应用结果: %+v", res)
	}
	if ck.last != nil || ck.cache.len() != 0 {
		t.Fatalf("取消结果不应更新基线或写缓存")
	}

	// 下一次开始新的检查：没有基线，必须重新 OCR
	if res2 := ck.Check(nil); res2.Outcome != ocrCheckMatched || !res2.OCRUsed {
		t.Fatalf("取消后重新开始应重新识别: %+v", res2)
	}
	if recognizes != 2 {
		t.Fatalf("取消结果未复用: %d", recognizes)
	}
}

func TestOCRConditionCheckCancelDuringRetry(t *testing.T) {
	captures := 0
	stop := make(chan struct{})
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestNoMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	ocrTestUseFastTiming(ck)
	waitReached := false
	ck.sleep = func(s <-chan struct{}, d time.Duration) bool {
		if d == ck.pollInterval {
			waitReached = true
			close(stop)
			return false
		}
		return true
	}

	if res := ck.Check(nil); res.Outcome != ocrCheckContinue {
		t.Fatalf("首次应未满足: %+v", res)
	}
	if res := ck.Check(stop); res.Outcome != ocrCheckCanceled {
		t.Fatalf("等待画面变化期间停止应取消: %+v", res)
	}
	if !waitReached || captures != 2 {
		t.Fatalf("应进入等待画面变化且不再补拍: wait=%v captures=%d", waitReached, captures)
	}
}

// ---------- clicker 串行与状态 ----------

func TestClickerOCRSkipsClickWhenAlreadyMatched(t *testing.T) {
	var c clicker
	c.init(1000)
	c.armWait = time.Millisecond
	var clicks atomic.Int32
	c.clickFn = func(stop <-chan struct{}) bool {
		clicks.Add(1)
		return true
	}
	cfg := ocrTestCondition(ocrTestMatchRule()...)
	cfg.Enabled = true
	req := &ocrConditionStart{
		cfg:    cfg,
		region: ocrTestRegion(),
		capture: func(x, y, w, h int32) (*image.Gray, error) {
			return ocrTestImage(int(w), int(h), 0), nil
		},
		recognize: func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil },
		sleep:     func(stop <-chan struct{}, d time.Duration) bool { return true },
	}
	if !c.startWithOCR(req) {
		t.Fatalf("startWithOCR 失败")
	}
	ocrCondWait(t, 3*time.Second, func() bool { return c.state() == stateStopped }, "启动前已满足应直接停止")
	if got := clicks.Load(); got != 0 {
		t.Fatalf("启动前已满足不应再点击: %d", got)
	}
	st := c.ocrConditionStatus()
	if !st.Enabled || st.Running || st.StopKind != ocrCondStopMatched {
		t.Fatalf("启动前命中的停止状态不对: %+v", st)
	}
}

func TestClickerOCRStrictSerial(t *testing.T) {
	var c clicker
	c.init(1000)
	c.armWait = time.Millisecond
	var clicks atomic.Int32
	c.clickFn = func(stop <-chan struct{}) bool {
		n := clicks.Add(1)
		return n <= 1
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var ocrCalls atomic.Int32
	cfg := ocrTestCondition(ocrTestNoMatchRule()...)
	cfg.RetryDelayMs = ocrCondMinDelayMs // 稳定等待尽量短
	cfg.Enabled = true
	req := &ocrConditionStart{
		cfg:    cfg,
		region: ocrTestRegion(),
		capture: func(x, y, w, h int32) (*image.Gray, error) {
			return ocrTestImage(int(w), int(h), int(clicks.Load())), nil
		},
		recognize: func(img image.Image) ([]OCRLine, error) {
			if ocrCalls.Add(1) == 2 {
				once.Do(func() { close(started) })
				<-release
			}
			return ocrTestFrameLine(), nil
		},
		sleep: func(stop <-chan struct{}, d time.Duration) bool { return true },
	}
	if !c.startWithOCR(req) {
		t.Fatalf("startWithOCR 失败")
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("点击后的 OCR 检查未开始")
	}
	time.Sleep(120 * time.Millisecond)
	if got := clicks.Load(); got != 1 {
		t.Fatalf("严格串行被破坏：OCR 未结束就点击了 %d 次", got)
	}
	close(release)
	ocrCondWait(t, 3*time.Second, func() bool { return c.state() == stateStopped }, "第二次点击后停止")
	if got := clicks.Load(); got != 2 {
		t.Fatalf("OCR 结束后应只再点一次（第二次点击请求停止）: %d", got)
	}
}

// TestClickerOCRNoResponseKeepsRetrying 画面长时间无变化时不能自动停止，
// 要按节奏持续重试点击，直到用户手动停止。
func TestClickerOCRNoResponseKeepsRetrying(t *testing.T) {
	var c clicker
	c.init(1000)
	c.armWait = time.Millisecond
	var clicks atomic.Int32
	c.clickFn = func(stop <-chan struct{}) bool {
		clicks.Add(1)
		return true
	}
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestNoMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	ocrTestUseFastTiming(ck)
	c.condCheck = ck

	stop := make(chan struct{})
	done := make(chan struct{})
	go c.loop(stop, done)
	ocrCondWait(t, 3*time.Second, func() bool { return clicks.Load() >= 4 }, "无响应时应持续自动重试")
	close(stop)
	ocrCondWait(t, 2*time.Second, func() bool { return c.state() == stateStopped }, "手动停止后结束")
	if got := clicks.Load(); got < 4 {
		t.Fatalf("无响应不应自动停止: clicks=%d", got)
	}
}

func TestClickerOCRDisabledBehavior(t *testing.T) {
	var c clicker
	c.init(1000)
	c.armWait = time.Millisecond
	var calls atomic.Int32
	c.clickFn = func(stop <-chan struct{}) bool {
		return calls.Add(1) <= 3
	}
	if !c.startWithOCR(nil) {
		t.Fatalf("startWithOCR(nil) 失败")
	}
	ocrCondWait(t, 3*time.Second, func() bool { return c.state() == stateStopped }, "无条件下点击停止")
	if calls.Load() != 4 {
		t.Fatalf("无条件时点击次数不对: %d", calls.Load())
	}
	st := c.ocrConditionStatus()
	if st.Enabled || st.Running || st.StopKind != ocrCondStopNone {
		t.Fatalf("未启用条件不应有状态: %+v", st)
	}
}

func TestClickerCondStatusManualStop(t *testing.T) {
	var c clicker
	c.init(20)

	c.resetCondStatus(true)
	c.applyCondResult(ocrCheckResult{
		Outcome: ocrCheckMatched,
		Eval: ocrConditionEval{Matched: true, Passed: 1, Total: 1,
			Matches: []string{"命中"}},
	})
	c.markCondManualStop()
	st := c.ocrConditionStatus()
	if st.Running || st.StopKind != ocrCondStopMatched || len(st.Matches) != 1 {
		t.Fatalf("手动停止不应覆盖自然命中结果: %+v", st)
	}

	c.resetCondStatus(true)
	c.applyCondResult(ocrCheckResult{
		Outcome: ocrCheckContinue,
		Eval: ocrConditionEval{Passed: 0, Total: 1,
			Failures: []string{"未满足"}},
	})
	c.markCondManualStop()
	st = c.ocrConditionStatus()
	if st.HasEval || st.Passed != 0 || len(st.Failures) != 0 || st.StopKind != ocrCondStopNone {
		t.Fatalf("手动停止应清掉未满足详情: %+v", st)
	}

	c.resetCondStatus(true)
	c.applyCondResult(ocrCheckResult{Outcome: ocrCheckFailed, Reason: "boom"})
	c.markCondManualStop()
	if st = c.ocrConditionStatus(); st.StopKind != ocrCondStopFailed || st.FailureReason != "boom" {
		t.Fatalf("手动停止应保留自然失败原因: %+v", st)
	}
	c.clearOCRConditionStatus()
	st = c.ocrConditionStatus()
	if st.Enabled || st.StopKind != ocrCondStopNone || st.FailureReason != "" {
		t.Fatalf("下一次操作后应清空残留状态: %+v", st)
	}
}

func TestOCRConditionCheckerPhaseReporting(t *testing.T) {
	captures := 0
	ck := newOCRConditionChecker(ocrTestCondition(ocrTestMatchRule()...), ocrTestRegion(),
		ocrTestCaptureVariant(0, &captures),
		func(img image.Image) ([]OCRLine, error) { return ocrTestFrameLine(), nil })
	var phases []ocrConditionPhase
	ck.onPhase = func(p ocrConditionPhase) { phases = append(phases, p) }
	ck.sleep = func(stop <-chan struct{}, d time.Duration) bool { return true }

	ck.Check(nil)
	want := []ocrConditionPhase{ocrCondPhaseCapture, ocrCondPhaseOCR}
	if len(phases) != len(want) {
		t.Fatalf("阶段上报不对: %v", phases)
	}
	for i := range want {
		if phases[i] != want[i] {
			t.Fatalf("阶段 %d=%v want %v（全部 %v）", i, phases[i], want[i], phases)
		}
	}
}
