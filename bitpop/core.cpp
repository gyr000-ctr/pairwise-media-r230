#include "core.hpp"

#include <bit>
#include <cstdint>
#include <vector>

namespace core {

namespace {

// 最近一次 parse 产生的错误编号；每次 parse 开头清空，errors() 返回它。
std::vector<int> g_last_errors;

// 单条记录允许的最大元素（uint32 字）数：长度字段计数超过该值即错误 1。
constexpr std::uint64_t kMaxCount = 256;

}  // namespace

std::vector<double> parse(const std::uint8_t* data, std::size_t n) {
  g_last_errors.clear();
  std::vector<double> results;

  if (data == nullptr || n == 0) {
    return results;
  }

  // p 始终指向当前记录的版本字节；所有读取都先做边界检查，畸形输入只会
  // 记入错误序列并按帧边界前进，不会越界访问或抛出异常。
  std::size_t p = 0;

  while (p < n) {
    const std::uint8_t version = data[p];

    // 版本号不支持：没有可用的长度宽度约定，只消费版本字节本身，
    // 从下一个字节继续尝试同步（坏版本前后的合法记录都要保留）。
    if (version != 1 && version != 2 && version != 3) {
      g_last_errors.push_back(3);
      ++p;
      continue;
    }

    // 三种版本的唯一结构差异：长度字段宽度（大端计数）与 v3 的尾部校验和。
    const unsigned width = (version == 1) ? 1u : (version == 2) ? 2u : 4u;
    const bool has_checksum = (version == 3);

    // 长度字段本身被截断（切点落在版本/长度字段内部）。
    if (n - p < 1 + width) {
      g_last_errors.push_back(4);
      break;
    }

    std::uint64_t count = 0;
    for (unsigned i = 0; i < width; ++i) {
      count = (count << 8) | static_cast<std::uint64_t>(data[p + 1 + i]);
    }

    const std::size_t body_offset = p + 1 + width;
    const std::uint64_t body_bytes = count * 4ULL;
    const std::uint64_t frame_bytes =
        static_cast<std::uint64_t>(1 + width) + body_bytes +
        (has_checksum ? 1ULL : 0ULL);

    // 长度越界：整条记录拒绝（错误 1），绝不按该长度分配或读取。
    // 若声明帧完整位于缓冲区中，按声明长度跳过以继续后续记录；
    // 否则缓冲区在该记录处结束，停止解析且不再追加截断错误。
    if (count > kMaxCount) {
      g_last_errors.push_back(1);
      if (static_cast<std::uint64_t>(n - p) >= frame_bytes) {
        p += static_cast<std::size_t>(frame_bytes);
        continue;
      }
      break;
    }

    const std::size_t payload_bytes = static_cast<std::size_t>(body_bytes);
    const std::size_t trailing = payload_bytes + (has_checksum ? 1u : 0u);

    // 载荷或 v3 校验字节不完整：记录截断（错误 4）。此时剩余字节都属于
    // 这条不完整记录，无法再定位后续帧，解析到此为止。
    if (n - body_offset < trailing) {
      g_last_errors.push_back(4);
      break;
    }

    const std::uint8_t* body = data + body_offset;

    // v3 校验：载荷全部字节之和模 256，与尾部校验字节比较。
    if (has_checksum) {
      std::uint32_t checksum = 0;
      for (std::size_t i = 0; i < payload_bytes; ++i) {
        checksum += static_cast<std::uint32_t>(body[i]);
      }
      const std::uint8_t stored = data[body_offset + payload_bytes];
      if (static_cast<std::uint8_t>(checksum & 0xFFu) != stored) {
        g_last_errors.push_back(2);
        // 校验失败只拒绝本条记录，帧边界完整，继续解析下一条。
        p = body_offset + payload_bytes + 1;
        continue;
      }
    }

    // 位图置位总数：每个小端 uint32 位图字的 popcount 之和。
    // 逐字解码而非按字节切片，切点落在元素内部时，不完整的尾记录
    // 根本不会被计入，已完整的记录统计与整条重算完全一致。
    std::uint64_t set_bits = 0;
    for (std::size_t i = 0; i < payload_bytes; i += 4) {
      const std::uint32_t word =
          static_cast<std::uint32_t>(body[i]) |
          (static_cast<std::uint32_t>(body[i + 1]) << 8) |
          (static_cast<std::uint32_t>(body[i + 2]) << 16) |
          (static_cast<std::uint32_t>(body[i + 3]) << 24);
      set_bits += static_cast<std::uint64_t>(std::popcount(word));
    }

    results.push_back(static_cast<double>(set_bits));
    p = body_offset + payload_bytes + (has_checksum ? 1u : 0u);
  }

  return results;
}

const std::vector<int>& errors() {
  return g_last_errors;
}

}  // namespace core
