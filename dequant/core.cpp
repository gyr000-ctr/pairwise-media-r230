#include "core.hpp"

#include <cstddef>
#include <cstdint>
#include <vector>

namespace core {
namespace {

// 单条记录允许的最大元素数（与同族任务的 MaxCount 保持一致）。
constexpr std::uint32_t kMaxCount = 256;

// 错误编号（见 README 规格节）。
constexpr int kErrTooLong = 1;
constexpr int kErrChecksum = 2;
constexpr int kErrVersion = 3;
constexpr int kErrTruncated = 4;

// 最近一次 parse 产生的错误编号序列；每次 parse 开头清空。
std::vector<int>& error_sink() {
  static std::vector<int> errs;
  return errs;
}

// 版本号 -> 长度字段宽度；不支持的版本返回 0。
std::size_t length_width(std::uint8_t ver) {
  switch (ver) {
    case 1:
      return 1;
    case 2:
      return 2;
    case 3:
      return 4;
    default:
      return 0;
  }
}

// 反量化：按二补码把 32 位码字重解释为有符号整数。
std::int32_t dequantize(std::uint32_t code) {
  return static_cast<std::int32_t>(code);
}

}  // namespace

std::vector<double> parse(const std::uint8_t* data, std::size_t n) {
  std::vector<int>& errs = error_sink();
  errs.clear();

  std::vector<double> out;
  if (n != 0) {
    // 记录至少含 2 个字节（版本 + 长度），上界 n/2；预留后解析过程不再分配。
    out.reserve(n / 2 + 1);
  }

  std::size_t pos = 0;
  while (pos < n) {
    const std::size_t frame_start = pos;
    const std::uint8_t ver = data[pos++];
    const std::size_t w = length_width(ver);

    if (w == 0) {
      // 错误 3：版本号不支持。该字节本身不构成帧头，跳过它继续扫描，
      // 后续字节仍按新帧头解释，保证坏记录之后解析可以继续。
      errs.push_back(kErrVersion);
      continue;
    }

    // 长度字段本身被截断：无法确定帧边界，停止解析。
    if (pos + w > n) {
      errs.push_back(kErrTruncated);
      break;
    }

    std::uint64_t count = 0;
    for (std::size_t k = 0; k < w; ++k) {
      count = (count << 8) | data[pos++];
    }

    // 错误 1 优先于错误 4：长度超限先判，截断后判。
    if (count > kMaxCount) {
      // 帧在缓冲区内完整时按声明帧长整体跳过并继续，使后续记录保持帧同步；
      // 帧超出缓冲区则无法定位下一帧，结束本次解析。
      const std::uint64_t need64 =
          static_cast<std::uint64_t>(pos - frame_start) + count * 4 +
          (ver == 3 ? 1ULL : 0ULL);
      errs.push_back(kErrTooLong);
      if (need64 <= static_cast<std::uint64_t>(n - frame_start)) {
        pos = frame_start + static_cast<std::size_t>(need64);
        continue;
      }
      break;
    }

    const std::size_t cnt = static_cast<std::size_t>(count);
    const std::size_t body_bytes = cnt * 4;
    const std::size_t have = n - pos;

    if (ver == 3) {
      // 体 + 1 字节校验和。
      if (body_bytes + 1 > have) {
        errs.push_back(kErrTruncated);
        break;
      }
      std::uint8_t sum = 0;
      for (std::size_t k = 0; k < body_bytes; ++k) {
        sum = static_cast<std::uint8_t>(sum + data[pos + k]);
      }
      const std::uint8_t expected = data[pos + body_bytes];
      if (sum != expected) {
        // 错误 2：校验不符。帧边界完整，跳过整帧后继续解析后续记录。
        pos += body_bytes + 1;
        errs.push_back(kErrChecksum);
        continue;
      }
    } else if (body_bytes > have) {
      errs.push_back(kErrTruncated);
      break;
    }

    // 逐元素反量化并按记录内顺序累加；只持有一个 double 状态量，
    // 不缓存任何载荷字节，任意切分与整条重算的运算顺序完全一致。
    double acc = 0.0;
    for (std::size_t k = 0; k < cnt; ++k) {
      const std::size_t p = pos + k * 4;
      const std::uint32_t code = static_cast<std::uint32_t>(data[p]) |
                                 (static_cast<std::uint32_t>(data[p + 1]) << 8) |
                                 (static_cast<std::uint32_t>(data[p + 2]) << 16) |
                                 (static_cast<std::uint32_t>(data[p + 3]) << 24);
      acc += static_cast<double>(dequantize(code));
    }
    out.push_back(acc);

    pos += body_bytes;
    if (ver == 3) {
      pos += 1;  // 校验和字节
    }
  }

  return out;
}

const std::vector<int>& errors() {
  return error_sink();
}

}  // namespace core
