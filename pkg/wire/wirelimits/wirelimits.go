// Package wirelimits 是 wire 协议的尺寸预算。
//
// 它刻意是一个**叶子**:不 import 本 module 里的任何别的包,于是传输层(daemon 的
// relaytransport)、RPC 层(protorpc)和服务端的中继端点可以各自取同一个数,而不必
// 有谁反向依赖谁。
package wirelimits

// MaxPayloadBytes 是一条 RPC **载荷**的上限,整条链路共用这一个数:桌面端 ↔ agentred
// 的直连、daemon 那条中继链路,以及浏览器接入服务端的那一跳。
//
// 各处必须同源。不同源的后果不是「大一点的请求
// 失败了」—— 超限时 gorilla 回 1009 并让读循环出错,于是**整条物理连接**被拆掉,而
// daemon 那条链路上跑着那台机器的全部虚拟通道,所有会话一起断线重连。
//
// 取小的那个数:中继上跑的是别的设备发来的字节,不是本机可信输入。
//
// 链路的读上限还要再加一个信封头(relayenvelope.MaxEnvelopeBytes)—— 中继上收到的
// 每一帧都是套过信封的载荷。
const MaxPayloadBytes int64 = 10 << 20

// MaxAttachmentBytes 是**一条消息里全部附件的原始字节总量**上限。
//
// 它从 MaxPayloadBytes 推导而不是另写一个字面量:上限必须同源,而超限的后果是整条
// 物理连接被拆掉、那台机器上所有会话一起重连。
//
// 取三分之二的算法:附件在 runtime.run 里以 base64 过线,膨胀 4/3,所以 2/3 的原始
// 字节 base64 之后正好占满载荷的 8/9,余下的 1/9(约 1.16 MB)留给正文、提及、模型键
// 与其余字段。
//
// 它管的是**总量**这一维。单张附件的上限与张数上限是另外两件事,各自在产生方那一侧
// (共享包 composer 与 chat_svc)—— 一张 5 MB 的图合法,四张 5 MB 一起发不合法。
//
// 桌面端跑本机 runtime 是进程内调用,一个字节都不过 wire,这个上限在那条路上不是
// 事故防线;它照样生效,因为一条消息能带多少附件不该因为它这一轮恰好跑在哪儿而不同。
const MaxAttachmentBytes int64 = MaxPayloadBytes * 2 / 3

// CtlAttachmentChunkBytes 是一块 ctl 附件内容的字节上限,CtlAttachmentPut.data 与
// CtlAttachmentGetResponse.data 共用这一个数。
//
// 它不取 MaxPayloadBytes 的量级:ctl 请求走的是账号服务端的 HTTP 接口(protojson),
// 那里的请求体上限是 1 MiB,而 bytes 在 protojson 里按 base64 膨胀 4/3 —— 512 KiB 的
// 原始字节加上元数据正好留得下余量。它同时远小于一条 wire 帧的预算,所以中继上的
// agentred 只是原样转发,也不会因为一块附件把整条物理连接拆掉。
const CtlAttachmentChunkBytes int64 = 512 << 10

// PortForwardChunkBytes 是一条转发流上一块响应体分片的目标大小。
//
// 它离 MaxPayloadBytes 有两个数量级的余量,这是有意的:超限的后果不是「这一块没送
// 到」,而是整条物理连接被拆掉,那台机器上所有会话一起断线重连。分片还要留得下同一
// 帧里的 stream_id 与信封头,所以这个数是「一块 body」的量,不是「一帧」的预算。
const PortForwardChunkBytes int64 = 256 << 10

// PortForwardWindowBytes 是转发流响应方向的默认信用窗口:生产者在「已发 - 已确认」
// 超过它之前不停地读本机 socket,超过之后停读,由内核的 TCP 窗口把压力还给被转发
// 的那个服务(理由见 wire.proto 的 PortForwardAckRequest)。
//
// 它必须大于 PortForwardChunkBytes —— 一个窗口里放不下一块分片,生产者连第一块都
// 发不出去;取十几块的量则让一次往返的 ack 延迟不至于把吞吐压成串行。
const PortForwardWindowBytes int64 = 4 << 20

// PortForwardUploadWindowBytes 与 PortForwardUploadWindowMessages 是一条转发流上行方向的
// 在途上限(已发出、设备还没确认写进本机服务),两个数任一到顶就停止从浏览器读。
//
// 只限字节挡不住小消息:一兆个一字节的消息在设备上排队,占的内存是数据本身的几十倍。
// 条数的取值让大块上传碰不到它,每秒几十个的小消息在一秒的往返时延下也碰不到。
const (
	PortForwardUploadWindowBytes    int64 = 1 << 20
	PortForwardUploadWindowMessages int64 = 128
)

// PortForwardConnUploadWindowBytes 与 PortForwardConnUploadWindowMessages 是**一条连接上
// 全部转发流**的上行在途总量上限,取三十二条满窗的流。
//
// 流的条数没有上限,只有每条流自己的窗口就给不出总量;而中继在每条虚拟通道上的缓冲
// 必须装得下对端合法的在途总量,装不下就会把一条守规矩的通道当成失控的断掉。
const (
	PortForwardConnUploadWindowBytes    = 32 * PortForwardUploadWindowBytes
	PortForwardConnUploadWindowMessages = 32 * PortForwardUploadWindowMessages
)
