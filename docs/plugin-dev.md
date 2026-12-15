# 插件开发规范（#73）

[English](en/plugin-dev.md) | **中文**

> 状态：v1（2026-12-15）。试点插件：`sms_aliyun`（阿里云短信）——按本规范全流程落地的活样本。

## 0. 设计立场

- **进程内编译时插件**：插件=仓库内遵循契约的 Go 包，注册进类型注册表。这保住两条发布铁律：单二进制 + `CGO_ENABLED=0`。**不做** 进程外插件/.so 动态加载；长尾 HTTP API 用通用 webhook 渠道兜底即可。
- **一渠道一文件**：延续 channels.md 铁律 3——平台政策变化只死一个适配器。
- **契约版本化**：插件声明 `api_version`，与 `bellapi.APIVersion` 不符直接拒载（编译不报错但注册时明确失败），杜绝"换库版后行为悄悄变了"。

## 1. 目录与注册

```
internal/channel/<family>.go     // 一个插件族一个文件（如 sms_channels.go）
internal/plugin/plugin.go        // Manifest 注册（校验 api_version/kind）
internal/plugintest/             // 一致性验收套件（见 §4）
```

init() 里成对注册（manifest + 工厂 = 一个插件，缺一即构建失败）：

```go
func init() {
	manifest := plugin.Manifest{
		Name:         "sms_aliyun",                  // 类型标识（渠道配置的 type）
		Kind:         "channel",
		Version:      "1.0.0",                       // 插件自身 semver
		APIVersion:   bellapi.APIVersion,            // 契约版本
		SecretFields: []string{"access_key_id", "access_key_secret"},
		Docs:         "docs/plugin-dev.md",
		Summary:      "阿里云短信：SendSms 模板短信送达手机号",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("sms_aliyun", buildAliyunSMS)          // channel.Register
	RegisterRecipientKeys("sms_aliyun", "to")       // 有"个人字段"才需要（recipients.go §语义）
}
```

## 2. 接口契约（bellapi.APIVersion = 1）

```go
type Channel interface {
	Name() string
	Send(ctx context.Context, msg bellapi.RenderedMessage) error
	RateLimit() (burst int, window time.Duration)
}
```

铁律（违反 = 不过验收）：

1. **不重试**：失败返回 error，指数退避是 dispatcher 的统一职责；4xx 配置类错误同样返回（审计可见，不静默吞）。
2. **不起协程、不碰库**：适配器只做"渲染消息 → 平台 API 调用"；状态需求走注入接口（如 `bellapi.QuotaLimiter`），不直连 store。
3. **错误串不带凭据**：delivery 明细和审计人人可读——access key/token/密码绝不出现在 error 里。
4. **恢复语义**：`msg.Resolved=true` 是恢复通知——不得当新故障投递（不做紧急优先级；工单类渠道按 DedupKey 关闭）。
5. **限流声明如实**：`RateLimit()` 填平台官方限额留余量（如官方 20/min 报 18/60s）。

## 3. 配置面

- 工厂收 `map[string]string`（扁平）；列表用管道/逗号分隔（`to`），结构化数组用 JSON 字段（如 smtp `accounts_json`）。
- 凭据字段：Manifest `SecretFields` 声明 + `internal/secret.SensitiveKeys` 落库加密 + UI 卡片 `type: 'secret'`——三处一致。
- 必须支持 `api_base` 覆盖（自建/代理网关/测试注入）与 `proxy` 出站代理（`newHTTPClient`）。

## 4. 验收门槛（plugintest）

**不跑一致性套件的插件不合并。**

```go
func TestMyPluginConformance(t *testing.T) {
	plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "sms_aliyun",
		Config:      myConfig(),            // 真实形态配置
		APIBaseKey:  "api_base",            // 套件注入 httptest 地址
		Credentials: []string{akID, secret}, // 断言不出现在错误串
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Code":"OK"}`))
		},
		Message: testMessage(),
	})
}
```

套件断言：构建成功；`RateLimit()` 为正；健康 API 送达成功；5xx/4xx 都以 error 浮出（且错误串无凭据）。在此之外，签名类插件**必须**加服务端重算验证（见 `sms_channels_test.go TestAliyunSMSSignature`——用收到的参数重算签名比对，独立实现算法定义在测试侧）。

## 5. 文档要求

- `docs/channels.md` 渠道表加行（限流声明 + 凭据字段）；
- `web/src/lib/channelSchema.js` UI 卡片；
- user-guide 渠道清单计数更新；
- 本文件的试点小节如有新范式需回填。

## 6. 试点：阿里云短信（sms_aliyun）

- 接口：Dysmsapi SendSms（RPC 风格签名 GET，HMAC-SHA1，纯 Go 无 SDK）；
- 配置：`access_key_id` / `access_key_secret`（加密）/ `sign_name` / `template_code` / `to`（手机号，管道或逗号分隔，支持 E.164）/ `content_var`（模板变量，默认 `content`）/ `region` / `api_base` / `proxy`；
- 模板约定：模板里放 `${content}` 变量，Bell 填渲染标题+正文（500 字截断；恢复自动带【已恢复】前缀）；
- 限流声明 30/min；错误只透传 API 的 Code/Message（如 `isv.BUSINESS_LIMIT_CONTROL` 流控）；
- 测试：conformance 全套 + 服务端签名重算 + 业务码错误 + E.164 + 缺配报错。

后续云商（腾讯云/华为云 SMS）按同规格扩展：各自的文件、各自的 manifest、同一验收套件。
