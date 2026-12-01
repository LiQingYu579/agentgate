package term

// ring 保存一个终端最近输出的 cap 字节，用"从会话开始算起的绝对字节偏移"寻址。
//
// 比如会话一共输出了 5,000,000 字节，缓冲只留最后 2 MiB，那么 start 大约是 2,900,000。
// 浏览器重连时说"我已经收到第 4,999,000 字节之前的内容"，我们就把 4,999,000 之后的
// 1000 字节补给它，一个字节都不多、不少。这就是"按偏移量续传"。
type ring struct {
	cap   int
	data  []byte
	start uint64 // data[0] 的绝对偏移
}

func newRing(capacity int) *ring { return &ring{cap: capacity} }

// end 是下一个字节的绝对偏移，也等于"到目前为止一共输出了多少字节"。
func (r *ring) end() uint64 { return r.start + uint64(len(r.data)) }

func (r *ring) write(p []byte) {
	r.data = append(r.data, p...)
	// 攒到 1.5 倍容量才裁剪一次，避免每次写入都搬动 2 MiB 数据。
	if len(r.data) > r.cap+r.cap/2 {
		drop := len(r.data) - r.cap
		r.data = append([]byte(nil), r.data[drop:]...)
		r.start += uint64(drop)
	}
}

// since 返回 offset 之后的全部内容。ok=false 表示 offset 已经被裁掉了（太旧），
// 或者比现有内容还新（来自另一个会话或网关重启前），调用方需要换别的办法。
func (r *ring) since(offset uint64) (out []byte, ok bool) {
	if offset < r.start || offset > r.end() {
		return nil, false
	}
	return append([]byte(nil), r.data[offset-r.start:]...), true
}

// all 返回缓冲里的全部内容。
func (r *ring) all() []byte { return append([]byte(nil), r.data...) }
