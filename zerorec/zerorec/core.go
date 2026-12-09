package zerorec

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

// errCap 是解析器固定保留的错误编号容量。错误码只有 1..4，
// 用 byte 存放以保证 Parser 自身占用为有界的固定大小（峰值 < 4KB），
// 任何输入都不会引发解析器内部的动态扩容。
const errCap = 1024

// 解析状态。
const (
	stVer  = 0 // 等待版本字节
	stCnt  = 1 // 正在读取 count 字段
	stBody = 2 // 正在读取记录主体
	stSum  = 3 // 等待 v3 校验和字节
	stSkip = 4 // 丢弃超长记录的声明字节
)

// Parser 逐字节增量解析记录流。
//
// 所有字段都是定长的：解析器不缓存整条记录，零值统计与校验和
// 均在字节流过时增量完成，因此任意分片切法都与整条重算等价，
// 且超长记录（count 可达 2^32-1）也只会逐字节跳过、不占内存。
type Parser struct {
	state   byte
	ver     byte
	cntW    byte // count 字段宽度（1/2/4）
	cntLeft byte // count 字段剩余字节数
	cnt     uint32
	body    uint64 // 主体剩余字节数
	skip    uint64 // 超长记录待丢弃字节数
	elem    uint32 // 当前元素的累加器
	elemPos byte   // 当前元素已收字节数 0..3
	zeros   int    // 当前记录已统计到的零值个数
	sum     byte   // v3 主体字节累加和
	errBuf  [errCap]byte
	errN    int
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
	return &Parser{}
}

func (p *Parser) addErr(c ErrCode) {
	if p.errN < len(p.errBuf) {
		p.errBuf[p.errN] = byte(c)
		p.errN++
	}
}

// Feed 喂入一段字节，返回本次解出的结果。
//
// 解析只依赖内部状态机而与分片边界无关：同一条记录无论被切到
// 多少个 chunk 中，每个零值元素都恰好统计一次。畸形记录只产生
// 错误编号、不产生输出，解析随即从下一条记录继续，永不 panic。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	var out []float64
	for _, b := range chunk {
		switch p.state {
		case stVer:
			w, ok := width(b)
			if !ok {
				// 坏版本：只消费这一个字节，下一字节重新作为记录起点。
				p.addErr(ErrVersion)
				continue
			}
			p.ver = b
			p.cntW = byte(w)
			p.cntLeft = byte(w)
			p.cnt = 0
			p.state = stCnt

		case stCnt:
			p.cnt = p.cnt<<8 | uint32(b)
			p.cntLeft--
			if p.cntLeft != 0 {
				continue
			}
			if p.cnt > MaxCount {
				// 超长记录：登记错误后按声明长度逐字节跳过，
				// 不缓冲主体；流在此期间结束也不再报截断。
				p.addErr(ErrTooLong)
				p.skip = uint64(p.cnt) * 4
				if p.ver == 3 {
					p.skip++ // 校验和字节
				}
				p.state = stSkip
				continue
			}
			p.body = uint64(p.cnt) * 4
			p.elem = 0
			p.elemPos = 0
			p.zeros = 0
			p.sum = 0
			if p.body == 0 {
				// 空主体记录直接收尾；v3 仍需读取校验和字节。
				if p.ver == 3 {
					p.state = stSum
				} else {
					out = append(out, float64(p.zeros))
					p.state = stVer
				}
			} else {
				p.state = stBody
			}

		case stBody:
			if p.ver == 3 {
				p.sum += b
			}
			p.elem |= uint32(b) << (8 * uint(p.elemPos))
			p.elemPos++
			if p.elemPos == 4 {
				if p.elem == 0 {
					p.zeros++
				}
				p.elem = 0
				p.elemPos = 0
			}
			p.body--
			if p.body != 0 {
				continue
			}
			if p.ver == 3 {
				p.state = stSum
			} else {
				out = append(out, float64(p.zeros))
				p.state = stVer
			}

		case stSum:
			if b == p.sum {
				out = append(out, float64(p.zeros))
			} else {
				p.addErr(ErrChecksum)
			}
			p.state = stVer

		case stSkip:
			p.skip--
			if p.skip == 0 {
				p.state = stVer
			}
		}
	}
	return out, nil
}

// Close 结束解析；若停在一条未完成记录的中间（头部、主体或
// 校验和缺失），补报一个截断错误。已判定为超长的记录不重复报错。
func (p *Parser) Close() error {
	switch p.state {
	case stCnt, stBody, stSum:
		p.addErr(ErrTrunc)
	}
	p.state = stVer
	return nil
}

// Errors 返回错误编号序列。
func (p *Parser) Errors() []ErrCode {
	if p.errN == 0 {
		return nil
	}
	out := make([]ErrCode, p.errN)
	for i, c := range p.errBuf[:p.errN] {
		out[i] = ErrCode(c)
	}
	return out
}
