package sumrec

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

// 增量解析状态。解析器是一个逐字节状态机：所有跨分片的上下文都保存在
// Parser 字段中，Feed 只是把新字节喂入状态机，因此无论调用方把记录流
// 切成何种大小的片段，解析结果与错误序列都与整条重算完全一致。
const (
	stVersion  byte = iota // 等待版本号字节
	stCount                // 收集大端计数（宽度由版本决定）
	stBody                 // 收集小端 uint32 元素体
	stChecksum             // 收集版本 3 的校验字节
	stSkip                 // 丢弃超长被拒记录的声明剩余字节
)

// Parser 逐字节增量解析记录流。
//
// 解析器自身不缓存整段输入：一条记录的头部与元素体在状态机中逐字节
// 消化，常驻状态只有十几个标量字段（外加错误编号序列），峰值工作内存
// 与分片大小、记录总长均无关（合法记录体最多 256*4 字节，且无需整块
// 暂存）。长度字段越界时只记录 ErrTooLong 并按声明长度用计数器跳过，
// 绝不按声明长度分配内存或切片，故畸形输入不会引发 panic 或进程退出。
type Parser struct {
	buf  []byte // 保留脚手架字段；状态机模式下不使用整块缓冲
	errs []ErrCode

	// 状态机当前阶段。
	stage byte

	// 当前记录的头部信息。
	ver   byte
	width int
	cnt   uint32 // 声明的元素个数

	// 大端计数的累加。
	cntAcc uint32
	cntGot int

	// 元素体解码与求和。
	sum      uint64 // 当前记录全部元素之和（最大 256*(2^32-1) < 2^40，float64 可精确表示）
	cksum    byte   // 版本 3 体字节的逐字节累加（自然按 256 取模）
	val      uint32 // 正在拼装的小端元素
	valGot   int    // 已收到的元素字节数 0..4
	doneElem uint32 // 已完整解出的元素数

	// 超长记录需要丢弃的剩余字节数（头部之后：cnt*4 体字节 + 可选校验字节）。
	skip uint64

	// Close 幂等标记。
	closed bool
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
	return &Parser{stage: stVersion}
}

// Feed 喂入一段字节，返回本次解出的每条合法记录的元素和（按流顺序，
// 每条记录一个 float64）。畸形记录通过 Errors() 上报错误编号，不会
// 使 Feed 返回 Go error，也不会中断后续记录的解析。
func (p *Parser) Feed(chunk []byte) ([]float64, error) {
	var out []float64
	for _, b := range chunk {
		switch p.stage {
		case stVersion:
			w, ok := width(b)
			if !ok {
				// 未知版本：该字节本身就是无法定宽的整条坏记录，
				// 上报后只跳过这一个字节，下一字节即下一条记录的起点。
				p.errs = append(p.errs, ErrVersion)
				continue
			}
			p.ver = b
			p.width = w
			p.cnt = 0
			p.cntAcc = 0
			p.cntGot = 0
			p.sum = 0
			p.cksum = 0
			p.val = 0
			p.valGot = 0
			p.doneElem = 0
			p.stage = stCount

		case stCount:
			p.cntAcc = p.cntAcc<<8 | uint32(b)
			p.cntGot++
			if p.cntGot < p.width {
				continue
			}
			p.cnt = p.cntAcc

			if p.cnt > MaxCount {
				// 长度越界：拒绝本条记录（错误编号 1）。计数是定宽
				// 字段，声明的剩余长度仍可精确计算；用计数器跳过而不
				// 分配任何与 cnt 成比例的内存，跳过完成后继续解析后续
				// 记录。
				p.errs = append(p.errs, ErrTooLong)
				remain := uint64(p.cnt) * 4
				if p.ver == 3 {
					remain++ // 版本 3 末尾还有一个校验字节
				}
				p.skip = remain
				p.stage = stSkip
				continue
			}

			switch {
			case p.cnt == 0 && p.ver == 3:
				// 空体版本 3：没有体字节，但仍有一个校验字节（期望值 0）。
				p.stage = stChecksum
			case p.cnt == 0:
				// 空载荷的版本 1/2：记录在计数后即完整，和为 0。
				out = append(out, 0.0)
				p.stage = stVersion
			default:
				p.stage = stBody
			}

		case stBody:
			// 校验和覆盖全部体字节（与测试构造器一致，byte 加法自然回绕）。
			p.cksum += b
			// 元素按小端拼装。
			p.val |= uint32(b) << uint(p.valGot*8)
			p.valGot++
			if p.valGot < 4 {
				continue
			}
			p.sum += uint64(p.val)
			p.val = 0
			p.valGot = 0
			p.doneElem++

			if p.doneElem < p.cnt {
				continue
			}
			if p.ver == 3 {
				p.stage = stChecksum
			} else {
				out = append(out, float64(p.sum))
				p.stage = stVersion
			}

		case stChecksum:
			if b != p.cksum {
				p.errs = append(p.errs, ErrChecksum)
			} else {
				out = append(out, float64(p.sum))
			}
			p.stage = stVersion

		case stSkip:
			// 丢弃超长记录声明的剩余字节；计数为 0 时立即回到记录边界。
			p.skip--
			if p.skip == 0 {
				p.stage = stVersion
			}
		}
	}
	return out, nil
}

// Close 结束解析。
//
// 流结束时若停在一条尚未收完整的普通记录上（头部计数/元素体/校验字节
// 缺失），追加 ErrTrunc。若停在 stSkip，则表示一条已报 ErrTooLong 的
// 记录其声明体未到齐——该记录已按长度越界拒绝，不再重复上报截断。
// Close 幂等，重复调用不会重复追加错误。
func (p *Parser) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	if p.stage != stVersion && p.stage != stSkip {
		p.errs = append(p.errs, ErrTrunc)
	}
	return nil
}

// Errors 返回按出现顺序排列的错误编号序列。
func (p *Parser) Errors() []ErrCode {
	return p.errs
}
