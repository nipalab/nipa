#pragma once

#include <chrono>
#include <cstdint>
#include <condition_variable>
#include <deque>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "core/conflicts/conflicts.h"
#include "core/daemon/cancel.h"
#include "core/daemon/client.h"
#include "core/daemon/connector.h"
#include "core/daemon/messages.h"
#include "core/diff/diff.h"
#include "core/history/history.h"
#include "core/locks/lock_policy.h"
#include "core/locks/readonly_guard.h"
#include "core/setup/checker.h"
#include "core/session/events.h"
#include "core/status/status.h"

namespace nipa::session {

// Change detection for the cached lists, so an unchanged reload emits no event.
std::string branch_fingerprint(const std::vector<daemon::Branch>& branches);
std::string tag_fingerprint(const std::vector<history::Tag>& tags);

struct SessionOptions {
    daemon::ConnectOptions connect;
    std::string root;  // clone root, passed to WatchRepo
    std::chrono::milliseconds unary_timeout{30000};
    std::chrono::milliseconds stream_timeout{std::chrono::hours(24)};
    std::chrono::milliseconds reconnect_min{1000};
    std::chrono::milliseconds reconnect_max{30000};
    std::chrono::seconds activity_interval{60};
    bool watch_activity = true;
    bool watch_sidecars = true;  // MetaWarnings after status changes
};

// Owns the daemon connection, one worker thread for requests and operations
// (FIFO), and two stream threads (WatchChanges and WatchEvents). Public methods
// never wait on the network, except status_blocking() and diff_blocking(),
// which return after their timeout.
//
// Event fields: OpQueued/OpStarted/OpFinished carry op_id and name (kind);
// OpStarted and OpProgress put the phase in message; OpProgress sets done/total;
// OpFinished sets ok, message and paths (empty = refresh everything).
// StatusChanged lists paths (empty when only the branch, head or pending
// operation changed); Connected carries the version in message.
// Data ops (conflicts, merge-godot, merge-tool, history, preview) finish with
// their result in OpFinished.data and binary parts in OpFinished.bytes.
// LocksChanged lists the files strict mode made read-only or writable again.
// WarningsChanged follows a changed MetaWarnings answer (sidecar_warnings()).
class Session {
public:
    explicit Session(SessionOptions options);
    ~Session();

    Session(const Session&) = delete;
    Session& operator=(const Session&) = delete;

    void start();
    void stop();

    EventQueue& events() { return events_; }

    bool connected() const;
    std::string version() const;
    status::StatusCache status_cache() const;
    std::vector<daemon::Branch> branches() const;
    std::vector<daemon::Commit> commits() const;
    std::vector<std::string> remotes() const;

    // Waits up to `timeout` for the first status. False on timeout or stop.
    bool status_blocking(std::chrono::milliseconds timeout);

    // The returned ids match the op_id of the events they produce; 0 when the session is stopped.
    std::int64_t submit_status();
    std::int64_t submit_branches();
    std::int64_t submit_commits();
    std::int64_t submit_stage(std::vector<std::string> add, std::vector<std::string> unstage);
    std::int64_t submit_restore(std::vector<std::string> paths);
    std::int64_t submit_update();
    std::int64_t submit_switch(std::string branch, std::string tag = {});
    std::int64_t submit_push(std::string message);
    std::int64_t submit_branch_create(std::string name, std::string from_branch);
    std::int64_t submit_branch_delete(std::string name);

    // Signs in to `server` unless a session exists: an SSH key when given, else the password.
    std::int64_t submit_sign_in(std::string server, std::string username, std::string password,
                                std::string key_path, std::string passphrase);

    // `body` is a DiffFiles request; the result is kept under `key` (DiffReady).
    std::int64_t submit_diff(const std::string& key, nlohmann::json body);
    std::optional<std::vector<diff::File>> diff_result(const std::string& key) const;
    bool diff_blocking(const std::string& key, std::chrono::milliseconds timeout);

    // Reads the snapshot (last synced) content of `path`, kept under `key` (BlobReady).
    std::int64_t submit_read_blob(const std::string& key, const std::string& path);
    std::optional<std::string> blob_result(const std::string& key) const;
    bool blob_known(const std::string& key) const;
    bool blob_blocking(const std::string& key, std::chrono::milliseconds timeout);

    enum class RevertAction { Start, Continue, Skip, Abort };

    std::vector<history::Tag> tags() const;
    conflicts::Set conflicts() const;
    std::int64_t submit_tags();
    // Merges `source_branch` into the current branch; conflicts wait in the clone.
    std::int64_t submit_merge(std::string source_branch);
    std::int64_t submit_merge_abort();
    std::int64_t submit_revert(RevertAction action, std::string target = {});
    // data: conflicts::to_json of the pending operation.
    std::int64_t submit_conflicts();
    // choice: ours, theirs, content (with `content`), working or delete.
    std::int64_t submit_resolve(std::string path, std::string choice, std::string content = {});
    // data: conflicts::to_json(GodotMerge); bytes["merged"].
    std::int64_t submit_merge_godot(std::string path);
    // Writes base/ours/theirs and the working copy of `path` under `dir`; data: the four paths.
    std::int64_t submit_prepare_merge_tool(std::string path, std::string dir);
    // data: history::to_json(Page).
    std::int64_t submit_history(std::string path, std::string start, int limit);
    // data: {"old": info, "new": info, "diff": stats}; bytes["old_png"], bytes["new_png"].
    std::int64_t submit_preview(nlohmann::json old_ref, nlohmann::json new_ref, int threshold, int max_size);

    // Lock-relevant extensions and strict read-only mode; `guard_state_path` persists the guarded files.
    void set_lock_options(std::vector<std::string> extensions, bool strict, std::string guard_state_path);
    // ttl_seconds of the locks submit_lock takes; 0 = they never expire.
    void set_lock_ttl(std::int64_t seconds);
    locks::LockPolicy locks() const;
    std::int64_t submit_locks();
    // Locks each clone path (callers pass the whole unit: asset plus its sidecars).
    std::int64_t submit_lock(std::vector<std::string> clone_paths);
    // Extends my expiring locks on the assets of `clone_paths` by the lock ttl (one hour without one).
    std::int64_t submit_lock_renew(std::vector<std::string> clone_paths);
    // Releases my locks on the assets of `clone_paths`; `any_holder` also releases others' when allowed.
    std::int64_t submit_unlock(std::vector<std::string> clone_paths, bool any_holder);
    // Asks the holder of the lock covering `clone_path` to release it (someone else's lock only).
    std::int64_t submit_lock_release_request(std::string clone_path, std::string message);
    // Fresh LockStatus push check; nullopt on timeout, stop or a daemon error.
    std::optional<locks::PushCheck> push_check_blocking(std::chrono::milliseconds timeout);

    // data: {"overwritten": [...]}, the local changes an update (empty branch and tag) or switch would replace.
    std::int64_t submit_sync_plan(std::string branch, std::string tag);
    // Shelves `paths` (untracked ones included); empty shelves every change.
    std::int64_t submit_shelve(std::string name, std::vector<std::string> paths);
    std::int64_t submit_shelve_apply(std::string shelf_id, bool keep);
    std::int64_t submit_shelve_abort();
    // data: shelves::to_json(List).
    std::int64_t submit_shelves();
    std::int64_t submit_shelve_drop(std::string shelf_id);

    std::vector<setup::SidecarWarning> sidecar_warnings() const;
    // Refreshes sidecar_warnings() from MetaWarnings{engine: godot}.
    std::int64_t submit_meta_warnings();
    // Completes `base` (editor settings, project prefix, minimum version) with
    // .nipaignore, the .godot/ state, sidecar warnings and the daemon version;
    // data: {"rows": setup::to_json(rows), "warnings": [...]}.
    std::int64_t submit_setup_check(setup::Inputs base);

private:
    struct Link {
        std::shared_ptr<daemon::Client> client;
        std::uint64_t generation = 0;
    };
    struct Outcome {
        Outcome() = default;
        Outcome(bool ok_, std::string message_, std::vector<std::string> paths_ = {})
            : ok(ok_), message(std::move(message_)), paths(std::move(paths_)) {}

        bool ok = true;
        std::string message;
        std::vector<std::string> paths;
        nlohmann::json data;
        std::map<std::string, std::string> bytes;
    };
    struct Task {
        std::int64_t id;
        std::string name;
        bool quiet;
        std::function<Outcome(std::int64_t)> run;
    };

    std::int64_t enqueue(std::string name, bool quiet, std::function<Outcome(std::int64_t)> run);
    void worker_loop();
    void watch_loop(const std::function<void(const daemon::Client&)>& body);
    void watch_changes_body(const daemon::Client& client);
    void watch_activity_body(const daemon::Client& client);
    void wait_backoff(std::chrono::milliseconds& backoff);
    bool stopping() const;

    Link ensure_connected();
    void run_on_link(const std::function<void(const daemon::Client&)>& fn);
    void drop_link(std::uint64_t generation, const std::string& reason);
    void apply_status(const nlohmann::json& reply);
    void load_status();
    void load_branches();
    void load_commits();
    void load_tags();
    void refresh_quietly(void (Session::*load)());
    // Reloads the caches an operation changed before its OpFinished, so UI refreshed on it reads fresh data.
    void refresh_after_op(const std::string& name);
    std::int64_t enqueue_lock_refresh(std::uint64_t ticket);
    bool refresh_locks();
    void apply_lock_options();
    void release_guard();
    conflicts::Set load_conflicts();
    void refresh_conflicts_async();
    bool load_meta_warnings();
    setup::GodotDirState probe_godot_dir(const std::string& project_prefix);
    std::string read_blob(const nlohmann::json& ref);
    Outcome run_stream_op(std::int64_t id, const std::string& name, const std::string& method,
                          const nlohmann::json& body);

    SessionOptions options_;
    daemon::CancelToken cancel_;
    EventQueue events_;

    mutable std::mutex mu_;
    std::condition_variable task_cv_;
    std::condition_variable wait_cv_;
    std::condition_variable cache_cv_;
    std::deque<Task> tasks_;
    std::int64_t next_id_ = 1;
    bool stopping_ = false;
    bool stopped_ = false;
    bool status_pending_ = false;
    std::uint64_t generation_ = 0;

    Link link_;
    std::string version_;
    status::StatusCache status_;
    std::vector<daemon::Branch> branches_;
    bool branches_loaded_ = false;
    std::vector<daemon::Commit> commits_;
    std::vector<std::string> remotes_;
    std::vector<history::Tag> tags_;
    bool tags_loaded_ = false;
    conflicts::Set conflicts_;
    bool conflicts_pending_ = false;
    std::vector<setup::SidecarWarning> warnings_;
    bool warnings_pending_ = false;
    struct BlobEntry {
        bool ok = false;
        std::string content;
    };
    std::map<std::string, std::vector<diff::File>> diffs_;
    std::map<std::string, std::uint64_t> diff_generation_;
    std::map<std::string, BlobEntry> blobs_;

    locks::LockPolicy locks_;
    std::string locks_fingerprint_;
    std::vector<std::string> lock_extensions_ = locks::default_extensions();
    std::int64_t lock_ttl_ = 0;
    bool strict_ = false;
    std::string guard_state_path_;
    std::unique_ptr<locks::ReadOnlyGuard> guard_;  // worker thread only
    bool locks_pending_ = false;
    std::uint64_t locks_ticket_issued_ = 0;
    std::uint64_t locks_ticket_done_ = 0;
    bool locks_ok_ = false;

    std::mutex connect_mu_;
    std::thread worker_;
    std::thread changes_thread_;
    std::thread activity_thread_;
};

}  // namespace nipa::session
