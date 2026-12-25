package portforward

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/tunnelheader"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 一条转发流的设备侧实现。
//
// 三条纪律决定了这个文件的形状,每一条都有对应的用例(stream_test.go):
//
//  1. **一块都不许丢。** terminal.go 的那套流控是有损的(队列满了丢最老的一块,再插
//     一行 [--- output throttled ---])。终端上少几行还看得懂,HTTP 响应体丢一块就是
//     文件损坏、页面白屏。这里没有任何一条丢弃分支。
//  2. **背压不许靠阻塞。** protorpc 的写锁全连接互斥、通知在读循环里同步派发,一条流
//     把 Notify 顶住,顶死的是同一条连接上所有别的会话(硬不变量 2)。所以生产者停的
//     是「从本机 socket 读」这一件事:未确认量顶到窗口就不再读,内核的 TCP 窗口把压力
//     原路还给被转发的那个服务。发通知在流自己的 goroutine 里,期间不握任何
//     open / close / ack 要用的锁。上行同理:读循环只把字节排进流自己的队列,写本机
//     服务在另一个 goroutine 里。
//  3. **101 之后不再解释内容。** 101 之前设备要在 HTTP 这一层读懂请求行与响应头(它要
//     写出请求行、要认出 101);之后两个方向都只搬字节,请求体的分块封装也随之停用。

// Notifier 把通知送回发起这条流的那个宿主。生产上就是 protorpc.Conn.Notify。
type Notifier func(*agentrewire.RpcNotification) error

// StreamOptions 是连接级注册面交出的那两件东西。
type StreamOptions struct {
	// Gate 是授权闸门。open 只经它拨号 —— 绕过它就等于把「转到哪台机器的哪个端口」
	// 交给调用方决定,而这条限制的立论正是不依赖任何客户端做对。
	Gate *Handlers
	// Notify 把通知写回这条连接。缺席时流照常跑,只是没人听得见。
	Notify Notifier
	// creditIdleTimeout 是响应方向「窗口已经满了却等不到 ack」的容忍上限,见
	// awaitCredit。0 用 defaultCreditIdleTimeout。不导出:它是实现内部的 liveness
	// 边界,不是调用方要配的东西(包内用例可以把它压到毫秒级)。
	creditIdleTimeout time.Duration
}

// Streams 是**一条连接上**开着的全部转发流。
//
// 生命周期跟着承载它的那条连接走(与 terminal.* 同形):连接一断 CloseAll,不留悬挂
// 的流,也不留悬挂的本机 socket。
type Streams struct {
	gate   *Handlers
	notify Notifier

	// creditIdleTimeout 见 StreamOptions。
	creditIdleTimeout time.Duration

	// unwatch 把这份流表从闸门的撤销面上摘下来。注销跟着 CloseAll 走 —— 承载这条
	// 连接的宿主本来就保证连接一断就 CloseAll(BindConn),撤销面因此不需要知道这台
	// 机器上有几条连接,也不会因为连接走掉而留下一份没人再看的流表。
	unwatch func()

	mu        sync.Mutex
	live      map[string]*stream
	reserving map[string]struct{}
	shut      bool
}

func NewStreams(options StreamOptions) *Streams {
	creditIdleTimeout := options.creditIdleTimeout
	if creditIdleTimeout <= 0 {
		creditIdleTimeout = defaultCreditIdleTimeout
	}
	streams := &Streams{
		gate:              options.Gate,
		notify:            options.Notify,
		creditIdleTimeout: creditIdleTimeout,
		live:              make(map[string]*stream),
		reserving:         make(map[string]struct{}),
	}
	if options.Gate != nil {
		// 订阅在构造这一步就完成,而不是交给宿主多写一行:一条能开流却收不到「这条
		// 映射没了」的流表,与规格「映射被删除或停用 → 正在进行的流立即关闭」直接
		// 冲突,而漏写它编译绿、测试绿,只有用户那条还在跑的转发看得出来。
		streams.unwatch = options.Gate.watchRevocations(streams)
	}
	return streams
}

// 流族自己的失败。三种都不是「这次访问不被允许」——那一族在 portforward.go。
var (
	// ErrStreamNotFound:close / ack 指向的流不存在。调用方的状态机落后了
	// 一步(它已经收尾了),或者它从没 open 过。
	ErrStreamNotFound = &rpcerror.Error{Code: rpcerror.CodePortForwardStreamNotFound, Message: "port forward: no such stream"}
	// ErrStreamExists:这条连接上已经有一条同号的流。流号由调用方生成,撞号是它的
	// bug,不能默默把前一条顶掉 —— 那会让两个下载互相截断。
	ErrStreamExists = &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: "port forward: stream id already in use"}
	// ErrConnectionGone:承载这些流的那条连接已经收尾,不再受理新的 open。
	ErrConnectionGone = &rpcerror.Error{Code: rpcerror.CodeInternal, Message: "port forward: carrying connection is gone"}
)

// maxStreamIDLength 与终端那一族取同一个量级:流号只是这条连接内的一个名字,长到
// 需要上限时它已经不是名字了。
const maxStreamIDLength = 128

// targetDialTimeout 覆盖**拨号**这一步:解析主机名、建 TCP 连接,https 再加上 TLS
// 握手。目标现在可以是设备所在网络里的另一台机器,比环回慢是常态;但连不上就是连不上,
// 拖长了只会让「目标连不上」这条答复来得更晚。
const targetDialTimeout = 10 * time.Second

// defaultCreditIdleTimeout 是响应方向「窗口已经满了、却连一条 ack 都等不到」的容忍
// 上限,见 awaitCredit。
//
// 取 2 分钟:窗口是 4 MiB、宿主每消费 1 MiB 回一次累计 ack,这个数因此等价于「消费者
// 得把速率维持在约 8.5 KiB/s 以上」。比这更慢的消费者会被判成已经走掉——而它正是这条
// 上限要收掉的东西:宿主放手之后不会再发 ack,没有上限的话 pump 会一直停在窗口上,
// 连它的流表项、goroutine 与到本机服务的 loopback 连接一起挂着(规格「每一种断开都要
// 有确定的收尾,不留悬挂的流」)。
const defaultCreditIdleTimeout = 2 * time.Minute

// DialTarget 是生产上那一条拨号:拨到声明里存着的目标。主机名在这台设备上解析。
//
// 它就住在闸门旁边,因为「只拨声明里的目标」这件事必须只有一个出处 —— 两个宿主各写
// 一份 net.Dial,迟早有一份把目标接成了请求里带来的值。
//
// https 目标在这里就把 TLS 握手做完,而不是交给第一次读写:握手失败(尤其是证书不
// 受信任)要落在 open 的应答上,用户才看得到「去勾忽略证书错误」这一句。证书按
// 这条映射自己的设置决定校不校验(规格决策 9)。
func DialTarget(ctx context.Context, target Target) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, targetDialTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(target.Host, strconv.Itoa(target.Port)))
	if err != nil || target.Scheme != "https" {
		return conn, err
	}
	tlsConn := tls.Client(conn, &tls.Config{
		ServerName: target.Host,
		// 用户为这一条映射明确勾了「忽略证书错误」(内网自签证书),见 Target.Insecure。
		InsecureSkipVerify: target.Insecure,
		// 转发流只会说 HTTP/1.1(请求头是这一层手写的),不能让服务端选成 h2。
		NextProtos: []string{"http/1.1"},
	})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// ---------- 请求这一侧 ----------

// bodyFraming 是设备把请求体写给上游时用的封装。
type bodyFraming int

const (
	// framingNone:没有请求体,或者已经升级(此后是纯字节,不封装)。
	framingNone bodyFraming = iota
	// framingVerbatim:调用方给了 Content-Length,字节逐字写过去,上游按长度读完。
	framingVerbatim
	// framingChunked:有请求体但长度未知(浏览器发的就是 chunked,宿主读到的是已经
	// 解过块的字节),设备重新按块封装,eof 时补上结束块。
	framingChunked
)

// openPlan 是一次 open 在**拨号之前**就能算清的全部东西。先算再拨,是为了让「请求行
// 本身就不合法」这种失败不至于先在那台设备上开一条连接。
//
// Host 与同源 Origin / Referer 要等拨号之后才填得上:它们说的是目标,而目标只在闸门里
// 从声明读出来(见 head)。
type openPlan struct {
	requestLine   string
	headers       http.Header
	publicHost    string
	contentLength string
	method        string
	framing       bodyFraming
	// mappingID 是这条流打开的那条声明。它跟着计划走而不是另外传一遍,因为撤销面认的
	// 正是它:声明被停用 / 删除时,要关的是「这条映射上的流」,流表得答得出这一格。
	mappingID int64
}

// head 拼出写给上游的完整请求头:请求行、Host、其余字段(同源 Origin / Referer 一并
// 改写成目标地址,避免应用做「Origin 主机 == Host」防跨站检查时误拒自己的页面)。
func (plan *openPlan) head(target Target) []byte {
	var head bytes.Buffer
	head.WriteString(plan.requestLine)
	fmt.Fprintf(&head, "Host: %s\r\n", hostHeader(target))
	for name, values := range plan.headers {
		switch {
		case name == "Origin" && len(values) == 1:
			fmt.Fprintf(&head, "Origin: %s\r\n", rewriteOrigin(values[0], plan.publicHost, target))
		case name == "Referer" && len(values) == 1:
			fmt.Fprintf(&head, "Referer: %s\r\n", rewriteReferer(values[0], plan.publicHost, target))
		default:
			for _, value := range values {
				fmt.Fprintf(&head, "%s: %s\r\n", name, value)
			}
		}
	}
	if key := target.accessKey.Reveal(); key != "" {
		fmt.Fprintf(&head, "%s: %s\r\n", appAccessHeader, key)
	}
	switch plan.framing {
	case framingVerbatim:
		fmt.Fprintf(&head, "Content-Length: %s\r\n", plan.contentLength)
	case framingChunked:
		head.WriteString("Transfer-Encoding: chunked\r\n")
	case framingNone:
		// 没有请求体就一格框架头都不写:上游在空行处就知道这个请求已经完整,不必
		// 等一个永远不来的 body。
		//
		// 刻意**不**半关写方向。升级请求同样没有请求体,却正要靠这个方向送 101
		// 之后的帧;而对普通请求,一个自带框架的请求头本来就不需要 FIN 才能被答复
		// (半关还会让 net/http 把请求 ctx 当作「客户端走了」取消掉)。
	}
	head.WriteString("\r\n")
	return head.Bytes()
}

// hostHeader 是目标的 host[:port]:端口等于协议默认值时省略(规格「上游改写」)。
func hostHeader(target Target) string {
	if target.Port == defaultPortFor(target.Scheme) {
		if strings.Contains(target.Host, ":") {
			return "[" + target.Host + "]" // IPv6 字面量在 Host 里必须带方括号
		}
		return target.Host
	}
	return net.JoinHostPort(target.Host, strconv.Itoa(target.Port))
}

// rewriteOrigin 在 Origin 与浏览器访问的 public_host 同源时把它改写成目标地址。
//
// 转发层已经把 Host 改成了目标的 host[:port],若把 Origin 留在浏览器侧的转发域名上,
// 任何按「Origin 主机 == Host」做防跨站检查的应用都会把自己的页面写操作当成跨站请求
// 403 拒掉。非同源、null、无法解析、多值或缺少 public_host 一律原样透传,让应用仍能
// 挡住真正的跨站请求。
func rewriteOrigin(value, publicHost string, target Target) string {
	u, err := url.Parse(value)
	if err != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !samePublicHost(u, publicHost) {
		return value
	}
	rewritten := target.Scheme + "://" + hostHeader(target)
	if strings.ContainsAny(rewritten, "\r\n") {
		return value
	}
	return rewritten
}

// rewriteReferer 在 Referer 的源与 public_host 同源时只替换 scheme+host,保留路径与查询串。
// 理由同 rewriteOrigin:部分防跨站实现也会核对 Referer 的主机是否等于 Host。
func rewriteReferer(value, publicHost string, target Target) string {
	u, err := url.Parse(value)
	if err != nil || !samePublicHost(u, publicHost) {
		return value
	}
	rewritten := *u
	rewritten.Scheme = target.Scheme
	rewritten.Host = hostHeader(target)
	out := rewritten.String()
	if strings.ContainsAny(out, "\r\n") {
		return value
	}
	return out
}

// samePublicHost 判一条 http/https URL 的主机与端口是否等于浏览器访问的 public_host
// (主机名不分大小写,省略端口时按 URL 自己的 scheme 归一化默认端口)。
func samePublicHost(u *url.URL, publicHost string) bool {
	if publicHost == "" || strings.HasSuffix(publicHost, ":") || strings.ContainsAny(publicHost, " \t\r\n/@?#\\") {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if u.Opaque != "" || u.User != nil || u.Host == "" {
		return false
	}
	originHost := u.Hostname()
	originPort, ok := parsePortForScheme(u.Port(), scheme)
	if originHost == "" || !ok {
		return false
	}
	pubURL, err := url.Parse(scheme + "://" + publicHost)
	if err != nil || pubURL.Opaque != "" || pubURL.User != nil || pubURL.Host == "" ||
		pubURL.Path != "" || pubURL.RawQuery != "" || pubURL.Fragment != "" {
		return false
	}
	pubHost := pubURL.Hostname()
	pubPort, ok := parsePortForScheme(pubURL.Port(), scheme)
	if pubHost == "" || !ok {
		return false
	}
	return strings.EqualFold(originHost, pubHost) && originPort == pubPort
}

func parsePortForScheme(portText, scheme string) (int, bool) {
	if portText == "" {
		return defaultPortFor(scheme), true
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

// rewriteResponseHeaders 是设备对上游应答头的两处改写(规格决策 11,只作用在被转发
// 这一跳):指向目标自己 origin 的 Location 变成相对地址,每条 Set-Cookie 去掉 Domain。
// 响应体一个字节都不改。
//
// 两处都只有设备做得了:只有它知道目标是什么。不改的话,登录之后会跳到浏览器够不着
// 的目标地址,目标域名下的 cookie 会被浏览器拒收。
func rewriteResponseHeaders(header http.Header, target Target) {
	if locations := header.Values("Location"); len(locations) > 0 {
		rewritten := make([]string, len(locations))
		for i, location := range locations {
			rewritten[i] = relativeIfSameOrigin(location, target)
		}
		header["Location"] = rewritten
	}
	if cookies := header.Values("Set-Cookie"); len(cookies) > 0 {
		rewritten := make([]string, len(cookies))
		for i, cookie := range cookies {
			rewritten[i] = withoutCookieDomain(cookie)
		}
		header["Set-Cookie"] = rewritten
	}
}

// relativeIfSameOrigin 把指向目标自己 origin 的地址改成相对地址,别的原样交回。
//
// 同源的判据是协议、主机(不分大小写)、端口(省略时按协议取默认值)三格都相同;协议
// 相对的 //host/path 按目标的协议算。改完的地址保留路径、查询串(与片段,如果有 ——
// 它从不发给服务器,却是跳转目标的一部分)。
func relativeIfSameOrigin(location string, target Target) string {
	u, err := url.Parse(location)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return location
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		scheme = target.Scheme
	}
	if scheme != target.Scheme || !strings.EqualFold(u.Hostname(), target.Host) {
		return location
	}
	port := defaultPortFor(scheme)
	if text := u.Port(); text != "" {
		parsed, convErr := strconv.Atoi(text)
		if convErr != nil {
			return location
		}
		port = parsed
	}
	if port != target.Port {
		return location
	}
	if strings.HasPrefix(u.Path, "//") {
		// 去掉 origin 之后它会被浏览器读成协议相对地址,指向另一个站点。
		return location
	}
	relative := url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment, RawFragment: u.RawFragment}
	if relative.Path == "" {
		relative.Path = "/"
	}
	return relative.String()
}

// withoutCookieDomain 去掉一条 Set-Cookie 里的 Domain 属性,其余属性原样保留。
//
// 按字面拆而不是交给 net/http 解析再写回:解析再序列化会顺手改掉它不认识或写法不同的
// 属性(大小写、Expires 的格式、扩展属性),而规格要的是「其余原样」。
func withoutCookieDomain(cookie string) string {
	parts := strings.Split(cookie, ";")
	kept := parts[:1]
	for _, attribute := range parts[1:] {
		name, _, _ := strings.Cut(attribute, "=")
		if strings.EqualFold(strings.TrimSpace(name), "domain") {
			continue
		}
		kept = append(kept, attribute)
	}
	return strings.Join(kept, ";")
}

func invalidParams(message string) error {
	return &rpcerror.Error{Code: rpcerror.CodeInvalidParams, Message: message}
}

// validToken 判一段字符串是不是 RFC 7230 的 token(方法名与头名都必须是)。
//
// 这道校验不是洁癖:方法名或头名里放进一个 CR/LF,写出去的就是两个请求 —— 请求走私
// 的入口正在这里,而这条流写的是一个**没有解析框架替它兜底**的裸 socket。
func validToken(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// wireRequestHeaders 把线上那一格折成 http.Header,顺带丢掉放不进一行的值。
func wireRequestHeaders(in map[string]*agentrewire.HeaderValues) http.Header {
	out := make(http.Header, len(in))
	for name, values := range in {
		if !validToken(name) {
			continue
		}
		for _, value := range values.GetValues() {
			if strings.ContainsAny(value, "\r\n") {
				continue
			}
			out.Add(name, value)
		}
	}
	return out
}

// wireHeaderValues 把应答头折回线上那一格。
func wireHeaderValues(in map[string][]string) map[string]*agentrewire.HeaderValues {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]*agentrewire.HeaderValues, len(in))
	for name, values := range in {
		out[name] = &agentrewire.HeaderValues{Values: append([]string(nil), values...)}
	}
	return out
}

// isUpgradeRequest 认出「这一跳在做协议升级」。两格都要:Connection 里列了 upgrade,
// 且 Upgrade 说了升到什么。
func isUpgradeRequest(headers http.Header) bool {
	if headers.Get("Upgrade") == "" {
		return false
	}
	for _, value := range headers.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func validContentLength(value string) bool {
	if value == "" {
		return false
	}
	length, err := strconv.ParseInt(value, 10, 64)
	return err == nil && length >= 0
}

// planOpen 把一次 open 折成写给上游的那段请求头(Host 除外,见 openPlan)。
//
// Host 由设备**重写**成目标的 host[:port],而不是原样带上调用方那一格:浏览器那一侧
// 的地址是转发域名或本机随机端口,虚拟主机按 Host 认站,Host 说的必须是它真的连到了
// 哪儿。
func planOpen(request *agentrewire.PortForwardOpenRequest) (*openPlan, error) {
	method := strings.ToUpper(strings.TrimSpace(request.GetMethod()))
	if method == "" {
		method = http.MethodGet
	}
	if !validToken(method) {
		return nil, invalidParams("port forward: invalid request method")
	}
	path := request.GetPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if strings.ContainsAny(path, " \t\r\n") {
		return nil, invalidParams("port forward: invalid request path")
	}

	headers := wireRequestHeaders(request.GetHeaders())
	dropAppAccessHeader(headers)
	upgrade := isUpgradeRequest(headers)
	framing, contentLength := framingNone, ""
	if request.GetHasBody() {
		if value := headers.Get("Content-Length"); validContentLength(value) {
			framing, contentLength = framingVerbatim, value
		} else {
			framing = framingChunked
		}
	}

	sanitized := tunnelheader.SanitizeWith(headers, tunnelheader.Options{AllowUpgrade: upgrade})
	return &openPlan{
		requestLine:   fmt.Sprintf("%s %s HTTP/1.1\r\n", method, path),
		headers:       sanitized,
		publicHost:    strings.TrimSpace(request.GetPublicHost()),
		contentLength: contentLength,
		method:        method,
		framing:       framing,
		mappingID:     request.GetMappingId(),
	}, nil
}

// ---------- 一条流 ----------

type stream struct {
	id        string
	mappingID int64
	target    Target
	conn      net.Conn
	reader    *bufio.Reader
	notify    Notifier
	method    string
	framing   bodyFraming

	// upload 是上行方向的收件队列:读循环往里放,pumpUpload 取出来写给本机服务。序号与
	// 在途上限都由它把关,对端不守规矩也撑不大这台设备的内存。
	upload *flowstream.Receiver

	// sender 管这条流的字节信用窗口与单一收尾原因(端口转发只计字节,条数不限)。
	sender   *flowstream.ByteSender
	upgraded atomic.Bool

	// creditIdleTimeout 见 StreamOptions;窗口满着却等不到 ack 超过它,这条流就认宿主
	// 已经走掉。
	creditIdleTimeout time.Duration
}

func newStream(id string, conn net.Conn, target Target, plan *openPlan, window int64, notify Notifier, creditIdleTimeout time.Duration) *stream {
	return &stream{
		id: id, mappingID: plan.mappingID, target: target, conn: conn, reader: bufio.NewReader(conn), notify: notify,
		method: plan.method, framing: plan.framing,
		upload: flowstream.NewReceiver(flowstream.Limits{
			Bytes:    wirelimits.PortForwardUploadWindowBytes,
			Messages: wirelimits.PortForwardUploadWindowMessages,
		}),
		sender:            flowstream.NewByteSender(window),
		creditIdleTimeout: creditIdleTimeout,
	}
}

func (st *stream) emit(notification *agentrewire.RpcNotification) error {
	if st.notify == nil {
		return nil
	}
	return st.notify(notification)
}

func (st *stream) setUpgraded(upgraded bool) {
	st.upgraded.Store(upgraded)
}

// activeFraming 说这一刻写往上游的字节该不该被封装。升级之后一律不封装:那时候流上
// 跑的已经不是 HTTP 了,设备没有立场解释它。
func (st *stream) activeFraming() bodyFraming {
	if st.upgraded.Load() {
		return framingNone
	}
	return st.framing
}

// awaitCredit 等到还有信用可用,回这一次最多能读多少字节。
//
// 返回 false 表示这条流已经收尾。这个等待是整套背压唯一的阻塞点,而它阻塞的是**这条
// 流自己的 goroutine**,不是连接的读循环、也不是它的写锁。
//
// **它必须有上限。** 宿主放手之后不会再发 ack,窗口一满就再没有谁来叫醒这个等待:
// 没有上限的话这条流、它的 goroutine 与到本机服务的 loopback 连接会一起挂到整条
// protorpc 连接被拆掉为止(而桌面端那条专属监听按设计握着长活租约,那条连接可以
// 活一整天)。上限按「最后一次 ack 之后静置了多久」算,等 101、等响应头那些与信用无关
// 的等待不会倒计时;
// 每次 ack 都把上限重新推满,所以只是慢、但一直在消费的宿主不会被误杀。
func (st *stream) awaitCredit() (int64, bool) {
	credit, err := st.sender.WaitCredit(context.Background(), st.creditIdleTimeout)
	if err == nil {
		return credit, true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		st.shutdown(flowstream.Outcome{
			Reason:  "host_gone",
			Message: "port forward: host stopped consuming the response",
		})
	}
	return 0, false
}

// ack 收下累计已消费字节数。累计而不是增量:丢一条只会让窗口暂时偏紧,下一条就把账
// 追平。倒退的与超过已发量的由 flowstream.ByteSender 按上界收 —— 对端的账错了不该让
// 设备侧的账跟着错;每次 ack 都会刷新静置上限。
func (st *stream) ack(consumed int64) {
	_ = st.sender.Ack(consumed)
}

// shutdown 关掉到本机服务的那条连接并唤醒等信用的生产者与等上行数据的写者。第一个说出
// 原因的人说了算(返回 true):宿主主动关流之后上游的读当然也会失败,但用户要听的是前一句。
func (st *stream) shutdown(reason flowstream.Outcome) bool {
	if !st.sender.Close(reason) {
		return false
	}
	st.upload.Close(reason)
	_ = st.conn.Close()
	return true
}

// uploadEOF 是上行正常结束时收件队列的收尾原因;别的原因都说明这条流正在被收掉。
const uploadEOF = "eof"

// uploadAckEvery 是攒到多少才回一次上行确认:窗口的四分之一,与响应方向同一个节奏。
var uploadAckEvery = flowstream.Progress{
	Bytes:    wirelimits.PortForwardUploadWindowBytes / 4,
	Messages: wirelimits.PortForwardUploadWindowMessages / 4,
}

var errEmptyUpload = errors.New("neither data nor eof")

func (st *stream) receiveUpload(upload *agentrewire.PortForwardUploadNotification) {
	if _, closed := st.sender.Outcome(); closed {
		return
	}
	err := errEmptyUpload
	if len(upload.GetData()) > 0 || upload.GetEof() {
		err = st.upload.Deliver(upload.GetSeq(), upload.GetData())
	}
	if err != nil {
		st.abortUpload(flowstream.Outcome{Reason: "protocol_error", Message: "port forward: upload rejected: " + err.Error()})
		return
	}
	if upload.GetEof() {
		// 已经排着的字节仍会先被取完,之后才轮到收尾。
		st.upload.Close(flowstream.Outcome{Reason: uploadEOF})
	}
}

// abortUpload 从读循环里收掉这条流。队列当场封住,关 socket 另开 goroutine —— https 目标
// 的 Close 要写一条告警,对端不读时会等上几秒。
func (st *stream) abortUpload(reason flowstream.Outcome) {
	st.upload.Close(reason)
	go st.shutdown(reason)
}

// pumpUpload 把上行字节按序写给本机服务,写完才回累计确认。它随这条流一起结束。
func (st *stream) pumpUpload() {
	for {
		message, err := st.upload.Take(context.Background())
		if err != nil {
			if outcome, _ := st.upload.Outcome(); outcome.Reason != uploadEOF {
				return
			}
			if st.wrote(st.writeUpstream(nil, true)) {
				st.ackUpload(flowstream.Progress{})
			}
			return
		}
		if !st.wrote(st.writeUpstream(message.Data, false)) || !st.ackUpload(uploadAckEvery) {
			return
		}
	}
}

// wrote 判一次写成没成;没成就收掉这条流并说明原因。
func (st *stream) wrote(err error) bool {
	if err == nil {
		return true
	}
	if st.shutdown(flowstream.Outcome{Reason: "upstream_error", Message: err.Error()}) {
		logger.Default().Warn("portforward.pumpUpload: 写本机服务失败", zap.String("streamId", st.id), zap.Error(err))
	}
	return false
}

func (st *stream) ackUpload(threshold flowstream.Progress) bool {
	progress, due := st.upload.AckIf(threshold)
	if !due {
		return true
	}
	if err := st.emit(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardUploadAck{
			PortForwardUploadAck: &agentrewire.PortForwardUploadAckNotification{
				StreamId: st.id, ConsumedBytes: uint64(progress.Bytes), ConsumedMessages: uint64(progress.Messages),
			},
		},
	}); err != nil {
		st.shutdown(flowstream.Outcome{Reason: "host_gone", Message: err.Error()})
		return false
	}
	return true
}

func (st *stream) writeUpstream(data []byte, eof bool) error {
	framing := st.activeFraming()
	if len(data) > 0 {
		if framing == framingChunked {
			if _, err := fmt.Fprintf(st.conn, "%x\r\n", len(data)); err != nil {
				return err
			}
		}
		if _, err := st.conn.Write(data); err != nil {
			return err
		}
		if framing == framingChunked {
			if _, err := io.WriteString(st.conn, "\r\n"); err != nil {
				return err
			}
		}
	}
	if eof && framing == framingChunked {
		if _, err := io.WriteString(st.conn, "0\r\n\r\n"); err != nil {
			return err
		}
	}
	return nil
}

// run 是这条流的生产者:读应答头 → 发响应头通知 → 按信用把 body 分片带回。
//
// 它把应答体的 Closer 交回给调用方而不是自己 defer 关掉,因为**关的次序要紧**:
// net/http 的 body.Close 在连接还活着时会先把剩下的字节 drain 干净(为了复用连接),
// 而一条被宿主中途关掉的下载,剩下的可能是几百兆 —— 必须先断 socket 再关 body,
// 那一次 drain 才会立刻以错误收场。
func (st *stream) run() (flowstream.Outcome, io.Closer) {
	response, err := st.readFinalResponse()
	if err != nil {
		return flowstream.Outcome{Reason: "upstream_error", Message: err.Error()}, nil
	}
	upgraded := response.StatusCode == http.StatusSwitchingProtocols
	st.setUpgraded(upgraded)
	rewriteResponseHeaders(response.Header, st.target)
	if emitErr := st.emit(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardResponse{
			PortForwardResponse: &agentrewire.PortForwardResponseNotification{
				StreamId: st.id,
				Status:   int32(response.StatusCode),
				Headers: wireHeaderValues(tunnelheader.SanitizeWith(response.Header, tunnelheader.Options{
					// 升级应答里的 Connection / Upgrade / Sec-WebSocket-Accept 要原样带回,
					// 宿主拿它们去完成与浏览器那一侧的握手。
					AllowUpgrade: upgraded,
					// Content-Length 在这个方向上是准的(设备逐字搬上游的 body),留着让
					// 浏览器显示得出下载进度;升级之后没有长度可言。
					AllowLength: !upgraded,
				})),
				Upgraded: upgraded,
			},
		},
	}); emitErr != nil {
		return flowstream.Outcome{Reason: "host_gone", Message: emitErr.Error()}, response.Body
	}

	source := io.Reader(response.Body)
	if upgraded {
		// 101 之后 body 那一格没有意义:ReadResponse 只读到头部为止,升级之后的字节
		// 有一部分已经躺在 bufio 里,继续读的必须是这个 reader 而不是裸 conn。
		source = st.reader
	}
	return st.copyBody(source), response.Body
}

// maxInterimResponses 是一次应答里最多容忍几条中间应答。与 net/http 自己那条客户端
// 路径取同一个数:上游正常最多回一两条,还在回就是它坏了,而这个循环读的是一个不受
// 本进程控制的 socket —— 没有上界的话,一个一直吐 1xx 的本机服务能把这条 goroutine
// 永远拴在那里。
const maxInterimResponses = 5

// isInterimStatus 判一个状态码是不是「还没说完」的中间应答。101 不算 —— 理由见下。
func isInterimStatus(status int) bool {
	return status >= 100 && status < 200 && status != http.StatusSwitchingProtocols
}

// readFinalResponse 读到上游那条**最终**应答,途中跳过全部中间应答。
//
// 1xx 不是最终应答。带 `Expect: 100-continue` 的请求(curl 对超过 1KB 的请求体自动
// 加这一格,浏览器与多数客户端在大上传时同理)上游会先回一条 `100 Continue`,RFC 9110
// 还允许它在最终应答之前回多条。把第一条读到的状态行当成最终应答,这条流就会在那条
// 空的 100 之后立刻以 eof 收尾 —— 上游真正的状态码、响应头与正文一个都到不了宿主,
// 而不带 Expect 的同一个请求却是好的。
//
// **101 不在此列**:它虽然也是 1xx,却是这条流的终点(此后是纯字节,见纪律 3),
// 要原样交给上面那一层。
func (st *stream) readFinalResponse() (*http.Response, error) {
	for interim := 0; ; interim++ {
		response, err := http.ReadResponse(st.reader, &http.Request{Method: st.method})
		if err != nil {
			return nil, err
		}
		if !isInterimStatus(response.StatusCode) {
			return response, nil
		}
		// 中间应答没有正文(ReadResponse 对 1xx 判定的长度就是 0),关掉它接着读下一条。
		_ = response.Body.Close()
		if interim >= maxInterimResponses {
			return nil, errors.New("port forward: too many 1xx responses from the local service")
		}
	}
}

// copyBody 把应答方向的字节按信用一块块带回。**没有任何一条丢弃分支** —— 取不到信用
// 就不读,而不是读了丢掉。
func (st *stream) copyBody(source io.Reader) flowstream.Outcome {
	buffer := make([]byte, wirelimits.PortForwardChunkBytes)
	for {
		credit, live := st.awaitCredit()
		if !live {
			return flowstream.Outcome{Reason: "closed", Message: "port forward: stream closed"}
		}
		if credit > int64(len(buffer)) {
			credit = int64(len(buffer))
		}
		n, err := source.Read(buffer[:credit])
		if n > 0 {
			if commitErr := st.sender.Commit(int64(n)); commitErr != nil {
				return flowstream.Outcome{Reason: "closed", Message: "port forward: stream closed"}
			}
			chunk := make([]byte, n)
			copy(chunk, buffer[:n])
			if emitErr := st.emit(&agentrewire.RpcNotification{
				Payload: &agentrewire.RpcNotification_PortForwardData{
					PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: st.id, Data: chunk},
				},
			}); emitErr != nil {
				return flowstream.Outcome{Reason: "host_gone", Message: emitErr.Error()}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return flowstream.Outcome{Reason: "eof", Message: "port forward: upstream finished"}
			}
			return flowstream.Outcome{Reason: "upstream_error", Message: err.Error()}
		}
	}
}

// pump 跑完一条流,并保证它**一定**留下一条收尾通知。
//
// 先把它从连接的流表里摘掉再发通知:宿主收到 closed 之后再拿这个流号来调什么,得到的
// 必须是 StreamNotFound,而不是一条已经死了的流。
func (st *stream) pump(owner *Streams) {
	reason, body := st.run()
	// 先断 socket,再关 body:次序反了,一次中途取消的大下载会卡在 net/http 的
	// drain 上(见 run 的注释)。
	st.shutdown(reason)
	if body != nil {
		_ = body.Close()
	}
	owner.forget(st)
	outcome, _ := st.sender.Outcome()
	_ = st.emit(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardClosed{
			PortForwardClosed: &agentrewire.PortForwardClosedNotification{
				StreamId: st.id, Code: outcome.Code, Reason: outcome.Reason, Message: outcome.Message,
			},
		},
	})
}

// ---------- 连接级的方法与上行通知 ----------

func (s *Streams) lookup(id string) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[id]
}

func (s *Streams) forget(st *stream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live[st.id] == st {
		delete(s.live, st.id)
	}
}

// windowFor 定这条流的信用窗口。0 用默认值;上限压在载荷硬顶之下没有意义(窗口不占
// 设备内存,分片才占),但下限必须容得下一块分片,否则第一块就发不出去。
func windowFor(requested uint64) int64 {
	if requested == 0 || requested > math.MaxInt64 {
		return wirelimits.PortForwardWindowBytes
	}
	return int64(requested)
}

// Open 开一条转发流:先把请求头算清、再经**闸门**拨号、写出请求头,最后才起生产者。
//
// 「映射不存在」「映射已停用」与目标连不上的三种原因都落在这一次调用的
// 应答上(闸门原样交回它们的领域码),而不是等到某条通知里 —— 宿主要拿它去渲染各自
// 的失败页。
func (s *Streams) Open(ctx context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
	id := request.GetStreamId()
	if id == "" || len(id) > maxStreamIDLength {
		return nil, invalidParams("port forward: invalid stream id")
	}
	if s.gate == nil {
		return nil, &rpcerror.Error{Code: rpcerror.CodeInternal, Message: "port forward: no gate wired on this host"}
	}
	plan, err := planOpen(request)
	if err != nil {
		return nil, err
	}
	if err := s.reserve(id); err != nil {
		return nil, err
	}
	defer s.release(id)

	// 拨号在闸门里,判定先于它 —— 这里没有第二条拨号路径。
	conn, target, err := s.gate.dialDeclared(ctx, request.GetMappingId(), fromVisitor(request))
	if errors.Is(err, errVisitorForbidden) {
		return s.forbidVisitor(id, plan)
	}
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(plan.head(target)); err != nil {
		_ = conn.Close()
		logger.Ctx(ctx).Warn("portforward.Open: 写请求头失败", zap.String("streamId", id), zap.Error(err))
		return nil, &rpcerror.Error{Code: rpcerror.CodeInternal, Message: "port forward: cannot write request to the target"}
	}

	st := newStream(id, conn, target, plan, windowFor(request.GetWindowBytes()), s.notify, s.creditIdleTimeout)
	if err := s.adopt(st); err != nil {
		_ = conn.Close()
		return nil, err
	}
	go st.pump(s)
	go st.pumpUpload() //nolint:gosec // G118: 流活得比这次 open 久,由 shutdown 收掉
	return &agentrewire.PortForwardOpenResponse{StreamId: id}, nil
}

// reserve 占住这个流号。占位与落表分成两步,是为了让**拨号不在锁里** —— 拨一次号最多
// 要 targetDialTimeout,握着流表拨就等于让同一条连接上别的流的 ack 排在它后面。
func (s *Streams) reserve(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shut {
		return ErrConnectionGone
	}
	if _, live := s.live[id]; live {
		return ErrStreamExists
	}
	if _, reserving := s.reserving[id]; reserving {
		return ErrStreamExists
	}
	s.reserving[id] = struct{}{}
	return nil
}

func (s *Streams) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reserving, id)
}

func (s *Streams) adopt(st *stream) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shut {
		return ErrConnectionGone
	}
	s.live[st.id] = st
	return nil
}

// Upload 收下一条上行通知。它跑在承载连接的读循环里,所以**只入队**:写本机服务在这条流
// 自己的 goroutine 里(见 pumpUpload)。流不在了就没有下文 —— 宿主会从那条流的收尾通知
// 听到原因。
func (s *Streams) Upload(upload *agentrewire.PortForwardUploadNotification) {
	if st := s.lookup(upload.GetStreamId()); st != nil {
		st.receiveUpload(upload)
	}
}

// rejectUpload 收掉一条没通过宿主闸门的上行所指的流。只丢掉那一条的话,流会带着一个永远
// 补不上的缺口挂在那里。
func (s *Streams) rejectUpload(id string, cause error) {
	if st := s.lookup(id); st != nil {
		st.abortUpload(flowstream.Outcome{Reason: "unauthorized", Message: cause.Error()})
	}
}

// Close 收尾一条流:关掉到本机服务的连接。收尾通知由这条流自己的 goroutine 发出 ——
// 这个方法不等它,否则一个写不动的对端会把调用方一起顶住。
func (s *Streams) Close(_ context.Context, request *agentrewire.PortForwardCloseRequest) (*agentrewire.Empty, error) {
	st := s.lookup(request.GetStreamId())
	if st == nil {
		return nil, ErrStreamNotFound
	}
	st.shutdown(flowstream.Outcome{Reason: "closed", Message: "port forward: closed by the host"})
	return &agentrewire.Empty{}, nil
}

// Ack 收下累计已消费字节数,并唤醒可能正等着信用的生产者。它必须是一个**永远很快**的
// 方法:它正是消费者用来解开背压的那一格。
func (s *Streams) Ack(_ context.Context, request *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
	st := s.lookup(request.GetStreamId())
	if st == nil {
		return nil, ErrStreamNotFound
	}
	consumed := request.GetConsumedBytes()
	if consumed > math.MaxInt64 {
		consumed = math.MaxInt64
	}
	st.ack(int64(consumed))
	return &agentrewire.Empty{}, nil
}

// revokeMapping 关掉这条连接上开在某条映射上的全部流:声明被停用或删除时,闸门经
// 撤销面调到这里。
//
// **摘表与关流在同一次调用里做完**,这是「立即」在实现上的全部内容:关流会让生产者
// goroutine 醒过来自己 forget,但那要经过一次调度,而宿主在那条窗口里拿着旧流号发来的
// 上行仍会被收下 —— 一条已经不被允许的转发因此还能再写进去一块。
//
// 关流本身只是几行赋值加一次 socket.Close,收尾通知由流自己的 goroutine 发出,所以这
// 条通路上没有任何一步会把调用方(声明族那次 RPC)顶住。
func (s *Streams) revokeMapping(mappingID int64, reason flowstream.Outcome) {
	s.mu.Lock()
	var doomed []*stream
	for id, st := range s.live {
		if st.mappingID == mappingID {
			doomed = append(doomed, st)
			delete(s.live, id)
		}
	}
	s.mu.Unlock()
	for _, st := range doomed {
		st.shutdown(reason)
	}
	s.announceRevoked(mappingID, reason)
}

// announceRevoked 告诉这条连接的对端:这条映射此刻起不再允许转发。
//
// **它与上面那几条 closed 是两件事,少了它规格不成立。** closed 只到达此刻正开着流的
// 那一方;而桌面端为一条映射绑的那条专属监听多半正闲着(用户开了标签页晾在那儿),
// 一条流都没有,却正是规格「断开与失败」里要「一并关掉」的东西。所以撤销要在声明这
// 一层也说一句 —— 发给每一条连接,不论它有没有流。
//
// **在自己的 goroutine 里发。** 调用方是声明族那一次 RPC,而它多半来自**另一条**连
// 接(别的客户端改的声明);Notify 要拿这条连接的写锁,同步发就等于让一个写不动的对
// 端把别人那次 SetEnabled / Delete 顶住 —— 与流的收尾通知不进调用方栈是同一条理由。
//
// 代价是它与那几条 closed 之间没有确定的先后。宿主两条都消费得起:closed 收尾的是
// 那一条流,revoked 关的是整条监听,谁先到都不会漏掉其中一件。
func (s *Streams) announceRevoked(mappingID int64, reason flowstream.Outcome) {
	if s.notify == nil {
		return
	}
	revoked := &agentrewire.PortForwardRevokedNotification{MappingId: mappingID, Reason: reason.Reason}
	go func() {
		_ = s.notify(&agentrewire.RpcNotification{
			Payload: &agentrewire.RpcNotification_PortForwardRevoked{PortForwardRevoked: revoked},
		})
	}()
}

// CloseAll 是连接断开时的收尾:每一条流都关掉,每一条都留下一条收尾通知(发得出去与
// 否是另一回事——对端可能正是那个走掉的人)。此后不再受理新的 open。
func (s *Streams) CloseAll() {
	if s.unwatch != nil {
		s.unwatch()
	}
	s.mu.Lock()
	s.shut = true
	live := make([]*stream, 0, len(s.live))
	for _, st := range s.live {
		live = append(live, st)
	}
	s.mu.Unlock()
	for _, st := range live {
		st.shutdown(flowstream.Outcome{Reason: "connection_closed", Message: "port forward: carrying connection closed"})
	}
}
