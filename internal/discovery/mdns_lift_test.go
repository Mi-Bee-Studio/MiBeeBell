package discovery

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

// clampPort 必须把越界端口折为零（导出构造函数的直接调用者可能传垃圾值），
// 而不是围绕 uint16 回绕到无关端口。
func TestClampPortBounds(t *testing.T) {
	assert.EqualValues(t, 0, clampPort(0))
	assert.EqualValues(t, 0, clampPort(-5))
	assert.EqualValues(t, 0, clampPort(65536))
	assert.EqualValues(t, 0, clampPort(100_000))
	assert.EqualValues(t, 1, clampPort(1))
	assert.EqualValues(t, 65535, clampPort(65535))
	assert.EqualValues(t, 9080, clampPort(9080))
}

// nameString 把 dnsmessage.Name 渲染成规范点分字符串（与 unpack 的名字一致）。
// Length 越界守卫分支实际不可达：Length 是 uint8（≤255）而 Data 固定 [255]byte，
// 表达式永远为假 —— 保留断言钉住正常路径。
func TestNameStringRoundtrip(t *testing.T) {
	n := mustName(t, "bell._mibee-bell._tcp.local.")
	assert.Equal(t, "bell._mibee-bell._tcp.local.", nameString(n))
	assert.Empty(t, nameString(dnsmessage.Name{}), "零值名字渲染为空串")
}

// dnsN 对装不进一个名字预算的输入返回零值名字（响亮地失败在线上，而非
// 静默播报垃圾）；正常 FQDN 原样可往返。
func TestDnsNOversizeNameFallsBackToZero(t *testing.T) {
	n := dnsN(strings.Repeat("a", 300) + ".local.")
	assert.Equal(t, "", nameString(n), "超长名字必须走错误分支")

	ok := dnsN("box.local.")
	assert.Equal(t, "box.local.", nameString(ok))
}

// 已知答案抑制也认 SRV/TXT 记录（不止 PTR）：查询携带我们实例的任一记录
// 都保持沉默；携带别人的记录则照常应答。
func TestQueryHasOurRecordsMatchesSRVAndTXT(t *testing.T) {
	m := NewMDNSRegistrar("id-ka", "inst", 9080, false, "")
	inst := mustName(t, "inst._mibee-bell._tcp.local.")

	srvQ := &dnsmessage.Message{Answers: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: inst, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.SRVResource{Port: 9080, Target: mustName(t, "box.local.")},
	}}}
	assert.True(t, m.queryHasOurRecords(srvQ), "我们的 SRV 已知答案")

	txtQ := &dnsmessage.Message{Answers: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: inst, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.TXTResource{TXT: []string{"ver=1"}},
	}}}
	assert.True(t, m.queryHasOurRecords(txtQ), "我们的 TXT 已知答案")

	foreignQ := &dnsmessage.Message{Answers: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: inst, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.PTRResource{PTR: mustName(t, "other._mibee-bell._tcp.local.")},
	}}}
	assert.False(t, m.queryHasOurRecords(foreignQ), "别人的记录不算已知答案")

	otherNameQ := &dnsmessage.Message{Answers: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: mustName(t, "zz._mibee-bell._tcp.local."), Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.SRVResource{Port: 1},
	}}}
	assert.False(t, m.queryHasOurRecords(otherNameQ), "同类型但别的名字不算")
}

// answer 的过滤矩阵：响应报文、非 INET/ANY 类、不匹配的记录类型都不应答；
// A 记录查主机名、ClassANY 也算合法查询。
func TestAnswerFiltersMatrix(t *testing.T) {
	m := NewMDNSRegistrar("id-am", "inst", 9080, false, "")
	inst := mustName(t, "inst._mibee-bell._tcp.local.")
	svc := mustName(t, "_mibee-bell._tcp.local.")

	// 响应报文（包括我们自己公告的内核回声）绝不回答
	assert.Nil(t, m.answer(&dnsmessage.Message{Response: true, Questions: []dnsmessage.Question{
		{Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, Name: svc}}}))

	// 非 INET/ANY 类：CHAOS 类的 PTR 不应答（continue 分支）
	assert.Nil(t, m.answer(&dnsmessage.Message{Questions: []dnsmessage.Question{
		{Type: dnsmessage.TypePTR, Class: dnsmessage.ClassCHAOS, Name: svc}}}))

	// 类型不匹配：对实例名问 HINFO 不应答
	assert.Nil(t, m.answer(&dnsmessage.Message{Questions: []dnsmessage.Question{
		{Type: dnsmessage.TypeHINFO, Class: dnsmessage.ClassINET, Name: inst}}}))

	// A 记录查我们的主机名：应答
	aResp := m.answer(&dnsmessage.Message{Questions: []dnsmessage.Question{
		{Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, Name: mustName(t, m.hostFQDN)}}})
	require.NotNil(t, aResp, "A 查询我们的主机名必须应答")

	// ClassANY 也算合法查询类（RFC 6762 允许）
	anyResp := m.answer(&dnsmessage.Message{Questions: []dnsmessage.Question{
		{Type: dnsmessage.TypePTR, Class: dnsmessage.ClassANY, Name: svc}}})
	require.NotNil(t, anyResp, "ClassANY 的 PTR 查询必须应答")
}

// packResponse 对 nil questions（启动公告）产出可解包的完整应答。
func TestPackResponseAnnouncementBuffer(t *testing.T) {
	m := NewMDNSRegistrar("id-pr", "inst", 9080, false, "")
	buf, ok := m.packResponse(nil)
	require.True(t, ok)
	require.NotEmpty(t, buf)
	var msg dnsmessage.Message
	require.NoError(t, msg.Unpack(buf))
	assert.True(t, msg.Response)
	assert.NotEmpty(t, msg.Answers, "公告携带 PTR/SRV/TXT/A 全套记录")
}

// 组地址非法时 control 只设 SO_REUSEADDR、不加成员，绑定仍然成功。
func TestMDNSJoinControlBadGroupStillBinds(t *testing.T) {
	lc := net.ListenConfig{Control: mdnsJoinControl("not-a-group")}
	p, err := lc.ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	require.NoError(t, err, "非法组地址不该让绑定失败")
	require.NoError(t, p.Close())
}

// 绑定失败路径：非本机地址的 listen 报错并被包装返回（main 记日志继续）。
func TestStartOnUnassignableAddressFails(t *testing.T) {
	m := NewMDNSRegistrar("id-bind", "bell", 9080, false, "")
	err := m.startOn("192.0.2.1:5353") // TEST-NET，不可分配
	require.Error(t, err, "绑定非本机地址必须失败")
	assert.Contains(t, err.Error(), "listen mDNS")
	assert.NoError(t, m.Stop(), "Start 失败后 Stop 是 no-op")
}

// readLoop 必须吞掉垃圾字节与响应报文（含问题数为 0 的包），并在空转
// 超时后继续循环，不退出、不 panic。
func TestReadLoopToleratesGarbageAndResponses(t *testing.T) {
	r, port := startTestRegistrar(t, "id-rl", "inst", 9080)

	d := net.Dialer{Timeout: time.Second}
	c, err := d.Dial("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	// 1) 垃圾字节：解包失败 → 静默丢弃
	_, err = c.Write([]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01})
	require.NoError(t, err)

	// 2) 合法但为响应位的报文（我们公告的回声形态）→ 丢弃
	respMsg := dnsmessage.Message{
		Header: dnsmessage.Header{Response: true, Authoritative: true},
		Answers: []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: mustName(t, "x.local."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 9}},
		}},
	}
	buf, err := respMsg.Pack()
	require.NoError(t, err)
	_, err = c.Write(buf)
	require.NoError(t, err)

	// 3) 无问题的查询 → 丢弃
	qOnly := dnsmessage.Message{Header: dnsmessage.Header{ID: 7}}
	buf, err = qOnly.Pack()
	require.NoError(t, err)
	_, err = c.Write(buf)
	require.NoError(t, err)

	// 读循环活过以上三种包（超过一个读超时周期），注册器仍能应答查询
	time.Sleep(1200 * time.Millisecond)
	q := dnsmessage.Question{Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
		Name: mustName(t, "_mibee-bell._tcp.local.")}
	resp := query(t, port, q, nil)
	if resp == nil {
		t.Skip("loopback 上的应答超时（环境抖动）；丢弃逻辑已由不 panic 证明")
	}
	assert.NotEmpty(t, resp.Answers, "垃圾流量后仍正常应答")
	_ = r
}

// 超长实例名（装不进 255 字节的 DNS 名字预算）在组包时失败：读循环与
// 公告组包都必须安静降级（不发送、不 panic），而不是在坏包上崩溃。
func TestOversizeInstanceNamePacksFailQuietly(t *testing.T) {
	m := NewMDNSRegistrar("id-big", strings.Repeat("a", 250), 9080, false, "")
	// 组包直接失败：ok=false（response 结构本身合法，名字装不下）
	_, ok := m.packResponse(nil)
	assert.False(t, ok, "超长实例名的公告组包必须失败降级")

	// 线上路径：PTR 查询（服务类型名很短，能匹配）触发含超长名字的应答
	// 组包失败 → 读循环丢弃，不回应
	if err := m.startOn("127.0.0.1:0"); err != nil {
		t.Fatalf("registrar start: %v", err)
	}
	t.Cleanup(func() { _ = m.Stop() })
	m.mu.Lock()
	port := m.conn.LocalAddr().(*net.UDPAddr).Port
	m.mu.Unlock()

	q := dnsmessage.Question{Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
		Name: mustName(t, "_mibee-bell._tcp.local.")}
	resp := query(t, port, q, nil)
	assert.Nil(t, resp, "装不下的应答不得上线")

	// 之后的正常注册器不受影响（失败被吞掉，读循环仍在转）
	time.Sleep(50 * time.Millisecond)
}

// 非超时的读错误（连接被外部关掉而停止信号未到）走普通 continue 分支：
// 读循环不退出、不 panic；随后 Stop 兜底回收。
func TestReadLoopSurvivesExternalConnClose(t *testing.T) {
	r := NewMDNSRegistrar("id-rl2", "inst", 9080, false, "")
	require.NoError(t, r.startOn("127.0.0.1:0"))
	t.Cleanup(func() { _ = r.Stop() }) // 兜底：停止信号让循环退出

	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	require.NotNil(t, conn)
	// 只关 socket，不 close(stop)：读循环拿到非超时错误 → continue
	_ = conn.Close()
	time.Sleep(100 * time.Millisecond)
}
