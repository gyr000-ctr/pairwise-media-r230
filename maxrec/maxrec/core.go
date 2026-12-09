package maxrec

import "errors"

// MaxCount 是单条记录允许的最大元素数。
const MaxCount = 256

// ErrCode 是错误编号。
type ErrCode int

// 错误编号表。
const (
	ErrTooLong  ErrCode = 1
	ErrChecksum ErrCode = 2
	ErrVersion  ErrCode = 3
	ErrTrunc    ErrCode = 4
)

// 解析状态。
const (
	stRecord = iota // 正在解析记录
	stSkip          // 正在丢弃超长记录的记录体
)

// errTrunc 是 Close 时发现截断记录返回的错误。
var errTrunc = errors.New("maxrec: truncated record")

// Parser 逐字节增量解析记录流。
//
// 记录格式：1 字节版本号（1/2/3），随后 w 字节大端元素计数
// （w 随版本为 1/2/4），随后 cnt 个 4 字节小端 uint32，
// 版本 3 的记录末尾另有 1 字节校验和（记录体全部字节之和模 256）。
type Parser struct {
	buf      []byte // 尚未构成完整记录的残留字节
	errs     []ErrCode
	state    int
	skipNeed int // stSkip 状态下还需丢弃的字节数
}

func width(ver byte) (int, bool) {
	switch ver {
	case 1:
		return 1, true
	case 2:
		return 2, true
	case 3:
		return 4, true
	}
	return 0, false
}

// New 构造解析器。
func New() *Parser {
	return &Parser{state: stRecord}
}

// Feed 喂入一段字节，返回本次解出的结果。
//
// 任意切分方式下结果与整条喂入一致：不完整记录的字节会保留到
// 下次 Feed 继续解析。畸形记录被记录到 Errors 并跳过，解析继续。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	var out []float64
	if len(p.buf) == 0 {
		// 无残留时直接在 chunk 上解析，只缓冲末尾不完整部分。
		n := p.parseRecords(chunk, &out)
		if n < len(chunk) {
			p.buf = append(p.buf, chunk[n:]...)
		}
		return out, nil
	}
	p.buf = append(p.buf, chunk...)
	n := p.parseRecords(p.buf, &out)
	// 压实残留，保持 buf 容量有界。
	rem := len(p.buf) - n
	copy(p.buf, p.buf[n:])
	p.buf = p.buf[:rem]
	return out, nil
}

// parseRecords 从 data 中解析尽可能多的完整记录，结果追加到 out，
// 返回消费的字节数；剩余字节不足以构成完整记录时停止。
func (p *Parser) parseRecords(data []byte, out *[]float64) int {
	n := 0
	for n < len(data) {
		if p.state == stSkip {
			m := p.skipNeed
			if rem := len(data) - n; m > rem {
				m = rem
			}
			p.skipNeed -= m
			n += m
			if p.skipNeed == 0 {
				p.state = stRecord
			}
			continue
		}
		rest := data[n:]
		ver := rest[0]
		w, ok := width(ver)
		if !ok {
			// 未知版本号：丢弃该字节，从下一字节重新同步。
			p.errs = append(p.errs, ErrVersion)
			n++
			continue
		}
		if len(rest) < 1+w {
			break
		}
		var cnt uint32
		for i := 0; i < w; i++ {
			cnt = cnt<<8 | uint32(rest[1+i])
		}
		csum := 0
		if ver == 3 {
			csum = 1
		}
		if cnt > MaxCount {
			// 超长记录：头部消费掉，记录体进入丢弃模式。
			p.errs = append(p.errs, ErrTooLong)
			n += 1 + w
			p.state = stSkip
			p.skipNeed = int(cnt)*4 + csum
			continue
		}
		total := 1 + w + int(cnt)*4 + csum
		if len(rest) < total {
			break
		}
		body := rest[1+w : 1+w+int(cnt)*4]
		if ver == 3 {
			var s byte
			for _, b := range body {
				s += b
			}
			if s != rest[total-1] {
				p.errs = append(p.errs, ErrChecksum)
				n += total
				continue
			}
		}
		var max uint32
		for i := 0; i+4 <= len(body); i += 4 {
			v := uint32(body[i]) | uint32(body[i+1])<<8 |
				uint32(body[i+2])<<16 | uint32(body[i+3])<<24
			if v > max {
				max = v
			}
		}
		*out = append(*out, float64(max))
		n += total
	}
	return n
}

// Close 结束解析并给出截断错误。
//
// 仍有半截记录未解析完时记录 ErrTrunc；处于丢弃超长记录体的
// 状态时流结束不算截断。
func (p *Parser) Close() error {
	if p.state == stRecord && len(p.buf) > 0 {
		p.errs = append(p.errs, ErrTrunc)
		p.buf = p.buf[:0]
		return errTrunc
	}
	return nil
}

// Errors 返回错误编号序列。
func (p *Parser) Errors() []ErrCode {
	return append([]ErrCode(nil), p.errs...)
}
