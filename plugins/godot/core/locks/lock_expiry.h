#pragma once

#include <cstdint>
#include <string>

namespace nipa::locks {

// The server's range for LockFileRequest.ttl_seconds.
constexpr std::int64_t kMinTtlSeconds = 60;
constexpr std::int64_t kMaxTtlSeconds = 7 * 24 * 3600;

std::int64_t unix_now();

// ttl_seconds for new locks from the configured hours; 0 = the lock never expires.
std::int64_t lock_ttl_seconds(int hours);

// ttl_seconds for a renewal: the configured one, or one hour when locks do not expire by default.
std::int64_t renew_ttl_seconds(std::int64_t configured);

// "expires in 2d 3h", "expired", or empty for a lock that never expires (0). Unix seconds.
std::string describe_expiry(std::int64_t expires_at, std::int64_t now);

}  // namespace nipa::locks
