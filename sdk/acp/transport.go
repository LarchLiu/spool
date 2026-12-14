package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ErrClosed = errors.New("ACP connection closed")

type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// PreparedRequest 允许调用方在有序分发时捕获请求所需状态，Run 异步执行。
// Done 在 Run 结束且回复写出或连接失效后调用，用于结算调用方持有的资源。
type PreparedRequest struct {
	Run  func() (any, *RPCError)
	Done func()
}

type Handler struct {
	Notification   func(context.Context, Request) error
	Request        func(context.Context, Request) (any, *RPCError)
	PrepareRequest func(context.Context, Request) PreparedRequest
}

type Limits struct {
	MessageBytes         int
	OutgoingMessageBytes int
	QueueSize            int
	PendingCalls         int
	Requests             int
	WriteTimeout         time.Duration
	RPCTimeout           time.Duration
}

func (l Limits) defaults() Limits {
	if l.MessageBytes <= 0 {
		l.MessageBytes = 2 << 20
	}
	if l.OutgoingMessageBytes <= 0 {
		l.OutgoingMessageBytes = l.MessageBytes
	}
	if l.QueueSize <= 0 {
		l.QueueSize = 256
	}
	if l.PendingCalls <= 0 {
		l.PendingCalls = 64
	}
	if l.Requests <= 0 {
		l.Requests = 32
	}
	if l.WriteTimeout <= 0 {
		l.WriteTimeout = 5 * time.Second
	}
	if l.RPCTimeout <= 0 {
		l.RPCTimeout = 10 * time.Second
	}
	return l
}

type envelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type received struct {
	message  envelope
	terminal error
}

type response struct {
	result json.RawMessage
	err    error
}

// orderedResult 在有序 dispatcher 应用 SDK 状态，不改变 Call 的结果交付接口。
// apply 只操作独立状态，不写调用方结果、不等待 RPC 或外部消费者。
type orderedResult struct {
	target any
	apply  func(json.RawMessage) error
}

type outgoing struct {
	ctx     context.Context
	data    []byte
	ack     chan error
	started atomic.Bool
}

// Connection 持续读取协议；有序投影与异步反向请求不能阻塞 reader。
// Handler 必须遵守 context 取消，不能无限等待外部消费者。
type Connection struct {
	reader   io.ReadCloser
	writer   io.WriteCloser
	handler  Handler
	limits   Limits
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	incoming chan received
	writes   chan *outgoing
	control  chan *outgoing
	wg       sync.WaitGroup
	mu       sync.Mutex
	err      error
	nextID   uint64
	pending  map[string]chan response
	ordered  map[string]func(json.RawMessage) error
	requests map[string]bool
}

// NewConnection 接管 reader／writer，断开时关闭它们；Close 必须能解除阻塞的 I/O。
// Handler 应遵守 context 取消，不能在回调中同步调用 Connection.Close。
func NewConnection(reader io.ReadCloser, writer io.WriteCloser, handler Handler, limits Limits) *Connection {
	limits = limits.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	c := &Connection{reader: reader, writer: writer, handler: handler, limits: limits,
		ctx: ctx, cancel: cancel, done: make(chan struct{}), incoming: make(chan received, limits.QueueSize),
		writes: make(chan *outgoing, limits.PendingCalls), control: make(chan *outgoing, limits.Requests+1),
		pending: make(map[string]chan response), ordered: make(map[string]func(json.RawMessage) error), requests: make(map[string]bool)}
	c.wg.Add(3)
	go c.readLoop()
	go c.writeLoop()
	go c.dispatchLoop()
	return c
}

func (c *Connection) Done() <-chan struct{} { return c.done }
func (c *Connection) Err() error            { c.mu.Lock(); defer c.mu.Unlock(); return c.err }

func (c *Connection) fail(err error) {
	if err == nil {
		err = ErrClosed
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	for key, waiter := range c.pending {
		waiter <- response{err: err}
		delete(c.pending, key)
		delete(c.ordered, key)
	}
	close(c.done)
	c.cancel()
	c.mu.Unlock()
	// 关闭 owned 通道，解除阻塞的 read/write；不让写超时遗留 goroutine。
	_ = c.reader.Close()
	_ = c.writer.Close()
}

func (c *Connection) Close() error {
	c.fail(ErrClosed)
	c.wg.Wait()
	return nil
}

func idKey(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", errors.New("missing ACP request ID")
	}
	if raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", errors.New("invalid ACP string ID")
		}
		return "s:" + value, nil
	}
	var value json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return "", errors.New("invalid ACP request ID")
	}
	value, ok := decoded.(json.Number)
	if !ok {
		return "", errors.New("ACP request ID must be a number or string")
	}
	// 精确规范化为非零十进制系数与指数；不经过浮点，也不展开巨大指数。
	number := value.String()
	sign := ""
	if number[0] == '-' {
		sign, number = "-", number[1:]
	}
	exponentText := "0"
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		exponentText, number = number[i+1:], number[:i]
	}
	fractionDigits := 0
	if i := strings.IndexByte(number, '.'); i >= 0 {
		fractionDigits = len(number) - i - 1
		number = number[:i] + number[i+1:]
	}
	number = strings.TrimLeft(number, "0")
	if number == "" {
		return "n:0", nil
	}
	coefficient := strings.TrimRight(number, "0")
	var exponent big.Int
	if _, ok := exponent.SetString(exponentText, 10); !ok {
		return "", errors.New("invalid ACP numeric ID exponent")
	}
	exponent.Add(&exponent, big.NewInt(int64(len(number)-len(coefficient)-fractionDigits)))
	return "n:" + sign + coefficient + "e" + exponent.String(), nil
}

func (c *Connection) readLoop() {
	defer c.wg.Done()
	reader := bufio.NewReaderSize(c.reader, min(c.limits.MessageBytes+1, 64<<10))
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > c.limits.MessageBytes {
			c.fail(errors.New("ACP message exceeds size limit"))
			return
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(bytes.TrimSpace(line)) != 0 {
			var message envelope
			if decodeErr := json.Unmarshal(line, &message); decodeErr != nil {
				c.fail(errors.New("invalid JSON on ACP stdout"))
				return
			}
			if message.JSONRPC != "2.0" || message.Method != "" && (message.Result != nil || message.Error != nil) || message.Method == "" && (message.Result == nil) == (message.Error == nil) {
				c.fail(errors.New("invalid ACP JSON-RPC envelope"))
				return
			}
			if len(message.ID) != 0 {
				if _, idErr := idKey(message.ID); idErr != nil {
					c.fail(idErr)
					return
				}
			} else if message.Method == "" {
				c.fail(errors.New("ACP response has no ID"))
				return
			}
			if !c.enqueue(received{message: message}) {
				return
			}
		}
		line = nil
		if err != nil {
			// EOF 排在此前 response/update 后面，避免正常退出丢掉末尾结果。
			c.enqueue(received{terminal: err})
			return
		}
	}
}

func (c *Connection) enqueue(value received) bool {
	select {
	case <-c.done:
		return false
	case c.incoming <- value:
		return true
	default:
		c.fail(errors.New("too many unread ACP messages"))
		return false
	}
}

func (c *Connection) dispatchLoop() {
	defer c.wg.Done()
	for {
		if c.ctx.Err() != nil {
			return
		}
		select {
		case <-c.done:
			return
		case value := <-c.incoming:
			if value.terminal != nil {
				c.fail(value.terminal)
				return
			}
			message := value.message
			if message.Method == "" {
				key, _ := idKey(message.ID)
				c.mu.Lock()
				waiter := c.pending[key]
				apply := c.ordered[key]
				delete(c.pending, key)
				delete(c.ordered, key)
				c.mu.Unlock()
				if waiter != nil {
					result := response{result: message.Result}
					if message.Error != nil {
						result.err = message.Error
					} else if apply != nil {
						result.err = apply(message.Result)
					}
					waiter <- result
				}
				continue
			}
			request := Request{ID: message.ID, Method: message.Method, Params: message.Params}
			if len(message.ID) != 0 {
				if !c.startRequest(message.ID, request) {
					return
				}
			} else if c.handler.Notification != nil {
				if err := c.handler.Notification(c.ctx, request); err != nil {
					c.fail(err)
					return
				}
			}
		}
	}
}

func (c *Connection) startRequest(id json.RawMessage, request Request) bool {
	key, _ := idKey(id)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return false
	}
	if c.requests[key] || len(c.requests) >= c.limits.Requests {
		c.mu.Unlock()
		c.fail(errors.New("duplicate or excessive ACP reverse requests"))
		return false
	}
	c.requests[key] = true
	c.wg.Add(1)
	c.mu.Unlock()
	prepared := PreparedRequest{}
	if c.handler.PrepareRequest != nil {
		prepared = c.handler.PrepareRequest(c.ctx, request)
	} else if c.handler.Request != nil {
		prepared.Run = func() (any, *RPCError) { return c.handler.Request(c.ctx, request) }
	}
	go func() {
		defer c.wg.Done()
		defer func() { c.mu.Lock(); delete(c.requests, key); c.mu.Unlock() }()
		if prepared.Done != nil {
			defer prepared.Done()
		}
		var result any
		rpcErr := &RPCError{Code: MethodNotFound, Message: "ACP client method is not supported"}
		if prepared.Run != nil {
			result, rpcErr = prepared.Run()
		}
		message := envelope{JSONRPC: "2.0", ID: id, Error: rpcErr}
		if rpcErr == nil {
			var err error
			message.Result, err = json.Marshal(result)
			if err != nil {
				message.Error = &RPCError{Code: InternalError, Message: "Could not encode ACP client response"}
				message.Result = nil
			}
		}
		if err := c.send(c.ctx, message, true); err != nil {
			// 仅重试一次固定内容的错误，丢弃不可编码或超限的结果／错误数据。
			fallback := envelope{JSONRPC: "2.0", ID: id,
				Error: &RPCError{Code: InternalError, Message: "Could not send ACP client response"}}
			if err := c.send(c.ctx, fallback, true); err != nil {
				// 即使原始 ID 太大、错误也写不出，对端仍能观察到明确断连。
				c.fail(fmt.Errorf("ACP client response failed: %w", err))
			}
		}
	}()
	return true
}

func (c *Connection) send(ctx context.Context, message envelope, control bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(data)+1 > c.limits.OutgoingMessageBytes {
		return errors.New("ACP outgoing message exceeds size limit")
	}
	item := &outgoing{ctx: ctx, data: append(data, '\n'), ack: make(chan error, 1)}
	queue := c.writes
	if control {
		queue = c.control
	}
	select {
	case <-c.done:
		return c.Err()
	case queue <- item:
	default:
		c.fail(errors.New("ACP writer queue is full"))
		return c.Err()
	}
	timer := time.NewTimer(c.limits.WriteTimeout)
	defer timer.Stop()
	select {
	case err := <-item.ack:
		return err
	case <-ctx.Done():
		// 写入确认与取消同时就绪时，以已完成的写入为准；否则会丢失提交屏障。
		select {
		case err := <-item.ack:
			return err
		default:
		}
		if item.started.Load() {
			c.fail(ctx.Err())
		}
		return ctx.Err()
	case <-timer.C:
		c.fail(errors.New("ACP write timed out"))
		return c.Err()
	case <-c.done:
		select {
		case err := <-item.ack:
			return err
		default:
			return c.Err()
		}
	}
}

func (c *Connection) writeLoop() {
	defer c.wg.Done()
	for {
		if c.ctx.Err() != nil {
			return
		}
		var item *outgoing
		// 控制回复优先；独立容量防止普通请求占满审批／取消通道。
		select {
		case item = <-c.control:
		default:
		}
		if item == nil {
			select {
			case <-c.done:
				return
			case item = <-c.control:
			case item = <-c.writes:
			}
		}
		item.started.Store(true)
		if err := item.ctx.Err(); err != nil {
			item.ack <- err
			continue
		}
		n, err := c.writer.Write(item.data)
		if err == nil && n != len(item.data) {
			err = io.ErrShortWrite
		}
		item.ack <- err
		if err != nil {
			c.fail(fmt.Errorf("ACP write failed: %w", err))
			return
		}
	}
}

// Call 的结果在此前通知完成投影后交付。prompt 的等待由调用者控制，
// 不能使用普通 RPC 的短超时截断长任务。
func (c *Connection) Call(ctx context.Context, method string, params, result any) error {
	if method != "session/prompt" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.limits.RPCTimeout)
		defer cancel()
	}
	return c.call(ctx, ctx, method, params, result, nil)
}

// call 将提交取消与响应等待分开；submitted 在写入结算后立即调用，不等待 dispatcher。
func (c *Connection) call(ctx, submitCtx context.Context, method string, params, result any, submitted func(error)) (err error) {
	defer func() {
		if submitted != nil {
			submitted(err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	waiter := make(chan response, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	if len(c.pending) >= c.limits.PendingCalls {
		c.mu.Unlock()
		return errors.New("too many pending ACP calls")
	}
	c.nextID++
	id := json.RawMessage(strconv.FormatUint(c.nextID, 10))
	key, _ := idKey(id)
	c.pending[key] = waiter
	if ordered, ok := result.(*orderedResult); ok {
		c.ordered[key] = ordered.apply
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.pending[key] == waiter {
			delete(c.pending, key)
			delete(c.ordered, key)
		}
		c.mu.Unlock()
	}()
	var value response
	sendErr := c.send(submitCtx, envelope{JSONRPC: "2.0", ID: id, Method: method, Params: body}, false)
	if submitted != nil {
		callback := submitted
		submitted = nil
		callback(sendErr)
	}
	if err := sendErr; err != nil {
		// 写入确认和 EOF 可能同时到达；已按序收到的响应仍然有效。
		select {
		case value = <-waiter:
		default:
			return err
		}
	} else {
		select {
		case value = <-waiter:
		case <-ctx.Done():
			select {
			case value = <-waiter:
			default:
				return ctx.Err()
			}
		case <-c.done:
			// reader 已按顺序交付的 response 优先于紧随其后的 EOF。
			select {
			case value = <-waiter:
			default:
				return c.Err()
			}
		}
	}
	if value.err != nil {
		return value.err
	}
	if ordered, ok := result.(*orderedResult); ok {
		result = ordered.target
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(value.result, result); err != nil {
		return errors.New("invalid ACP result")
	}
	return nil
}

func (c *Connection) Notify(ctx context.Context, method string, params any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(ctx, envelope{JSONRPC: "2.0", Method: method, Params: body}, true)
}
