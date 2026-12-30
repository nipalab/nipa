#include "core/locks/lock_expiry.h"

#include <algorithm>
#include <chrono>

namespace nipa::locks {
namespace {

std::string pair(std::int64_t big, const char* big_unit, std::int64_t small, const char* small_unit) {
    std::string out = std::to_string(big) + big_unit;
    if (small > 0) {
        out += " " + std::to_string(small) + small_unit;
    }
    return out;
}

}  // namespace

std::int64_t unix_now() {
    return std::chrono::duration_cast<std::chrono::seconds>(std::chrono::system_clock::now().time_since_epoch()).count();
}

std::int64_t lock_ttl_seconds(int hours) {
    return hours <= 0 ? 0 : std::min<std::int64_t>(std::int64_t{hours} * 3600, kMaxTtlSeconds);
}

std::int64_t renew_ttl_seconds(std::int64_t configured) {
    return configured <= 0 ? 3600 : std::clamp(configured, kMinTtlSeconds, kMaxTtlSeconds);
}

std::string describe_expiry(std::int64_t expires_at, std::int64_t now) {
    if (expires_at <= 0) {
        return {};
    }
    std::int64_t left = expires_at - now;
    if (left <= 0) {
        return "expired";
    }
    if (left >= 86400) {
        return "expires in " + pair(left / 86400, "d", left % 86400 / 3600, "h");
    }
    if (left >= 3600) {
        return "expires in " + pair(left / 3600, "h", left % 3600 / 60, "m");
    }
    return "expires in " + std::to_string((left + 59) / 60) + "m";
}

}  // namespace nipa::locks
