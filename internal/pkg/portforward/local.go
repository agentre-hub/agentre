package portforward

import (
	"context"
	"io"
	"sync"

	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// localQueueFrames 是进程内连接每个方向最多排着的帧数,相当于一条真连接的发送缓冲。
const localQueueFrames = 64

// NewLocalConn 交出一条连到**本机自己**的设备连接:两端都在这个进程里,serve 在设备那一端挂上它
// 答复的方法。本机的应用因此与远端的应用走同一条转发、过同一道闸门。
func NewLocalConn(serve func(device *protorpc.Conn)) DeviceConn {
	toDevice, toHost := make(chan []byte, localQueueFrames), make(chan []byte, localQueueFrames)
	done, once := make(chan struct{}), &sync.Once{}
	host := protorpc.NewConn(&localPipe{in: toHost, out: toDevice, done: done, once: once}, protorpc.NewRegistry())
	device := protorpc.NewConn(&localPipe{in: toDevice, out: toHost, done: done, once: once}, protorpc.NewRegistry())
	serve(device)
	go device.Serve(context.Background())
	go host.Serve(context.Background())
	return localConn{conn: host}
}

type localConn struct{ conn *protorpc.Conn }

func (c localConn) Conn() *protorpc.Conn    { return c.conn }
func (c localConn) Closed() <-chan struct{} { return c.conn.Done() }
func (c localConn) Release()                { _ = c.conn.Close() }

type localPipe struct {
	in   <-chan []byte
	out  chan<- []byte
	done chan struct{}
	once *sync.Once
}

func (p *localPipe) ReadFrame() ([]byte, error) {
	select {
	case frame := <-p.in:
		return frame, nil
	case <-p.done:
		return nil, io.EOF
	}
}

func (p *localPipe) WriteFrame(frame []byte) error {
	select {
	case p.out <- append([]byte(nil), frame...):
		return nil
	case <-p.done:
		return io.ErrClosedPipe
	}
}

func (p *localPipe) Close() error {
	p.once.Do(func() { close(p.done) })
	return nil
}

func (p *localPipe) Done() <-chan struct{} { return p.done }
