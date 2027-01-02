package desktop

// 覆盖率提升批次：平台访问器、非 Windows 服务桩、托盘健康轮询退出路径、
// 打开器真实启动路径。systray 事件循环本身需要图形会话，不在无头单测范围。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTraySupportedAndIcon(t *testing.T) {
	assert.True(t, TraySupported(), "linux/windows 构建必须带托盘实现")
	icon := TrayIcon()
	require.NotEmpty(t, icon)
	if runtime.GOOS != "windows" {
		assert.Equal(t, byte(0x89), icon[0], "非 Windows 渲染 PNG（魔数）")
	}
}

func TestDefaultDataDirShape(t *testing.T) {
	dir := DefaultDataDir()
	require.NotEmpty(t, dir)
	assert.Contains(t, strings.ToLower(dir), "mibee-bell")
}

func TestServiceStubsOffWindows(t *testing.T) {
	assert.False(t, IsServiceMode())
	assert.Equal(t, 1, RunUnderSCM(nil))
	assert.Equal(t, 1, ServiceCommand("install", nil))
}

func TestOpenersMatchOpenerPresence(t *testing.T) {
	// 打开器存在与否决定 Start 结果：有 xdg-open → nil；没有 → 报错不 panic
	_, lookErr := exec.LookPath("xdg-open")
	opener := lookErr == nil
	errURL := OpenURL("http://127.0.0.1:9080")
	if opener {
		assert.NoError(t, errURL)
	} else {
		assert.Error(t, errURL, "无打开器时应报错而非 panic")
	}
	// 文件夹打开器同一命令，Windows 才分流 explorer——此处不再重复断言
	_ = OpenFolder(DefaultDataDir())
}

func TestPollHealthExitsOnDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	done := make(chan struct{})
	close(done) // 立即退出：覆盖 select done 分支
	client := &http.Client{Timeout: time.Second}
	ch := make(chan struct{})
	go func() {
		pollHealth(done, client, srv.URL, "bell")
		close(ch)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	select {
	case <-ch:
	case <-ctx.Done():
		t.Fatal("pollHealth 未随 done 关闭返回")
	}
}
