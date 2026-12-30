#include "core/history/history.h"

namespace nipa::history {

std::vector<Tag> parse_tags(const nlohmann::json& j) {
    std::vector<Tag> out;
    auto list = j.find("tags");
    if (!j.is_object() || list == j.end() || !list->is_array()) {
        return out;
    }
    for (const auto& item : *list) {
        out.push_back({daemon::json_string(item, "name"), daemon::json_string(item, "commit_id"),
                       daemon::json_string(item, "message")});
    }
    return out;
}

nlohmann::json page_request(const std::string& root, const std::string& path, const std::string& start, int limit) {
    nlohmann::json request = {{"limit", limit}};
    if (!path.empty()) {
        request["path"] = path;
    }
    if (!start.empty()) {
        request["start_commit_id"] = start;
    }
    return {{"root", root}, {"request", request}};
}

Page parse_page(const nlohmann::json& reply, int limit) {
    Page page;
    page.commits = daemon::parse_commits(daemon::proxy_payload(reply));
    if (limit > 0 && static_cast<int>(page.commits.size()) >= limit) {
        page.next = page.commits.back().parent_1_id;
    }
    return page;
}

nlohmann::json to_json(const Page& page) {
    nlohmann::json commits = nlohmann::json::array();
    for (const auto& c : page.commits) {
        commits.push_back({{"id", c.commit_id},
                           {"hash", c.commit_hash},
                           {"parent", c.parent_1_id},
                           {"merge", !c.parent_2_id.empty()},
                           {"author", c.author_name},
                           {"email", c.author_email},
                           {"message", c.message},
                           {"created_at", c.created_at}});
    }
    return {{"commits", commits}, {"next", page.next}};
}

namespace {

// nipa://<server>/<org>/<project>/<section>; empty when `clone_url` names no project.
std::string project_link(const std::string& clone_url, const std::string& section) {
    std::string rest = clone_url;
    auto scheme = rest.find("://");
    if (scheme != std::string::npos) {
        rest = rest.substr(scheme + 3);
    }
    while (!rest.empty() && rest.back() == '/') {
        rest.pop_back();
    }
    int slashes = 0;
    for (char c : rest) {
        slashes += c == '/' ? 1 : 0;
    }
    if (slashes < 2 || rest.find("//") != std::string::npos) {
        return {};
    }
    return "nipa://" + rest + "/" + section;
}

// Percent-encodes everything but unreserved characters and '/'.
std::string encode_path(const std::string& path) {
    static const char* kHex = "0123456789ABCDEF";
    static const std::string kPlain = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~/";
    std::string out;
    for (char c : path) {
        if (kPlain.find(c) != std::string::npos) {
            out += c;
            continue;
        }
        auto byte = static_cast<unsigned char>(c);
        out += '%';
        out += kHex[byte >> 4];
        out += kHex[byte & 15];
    }
    return out;
}

}  // namespace

std::string commit_link(const std::string& clone_url, const std::string& commit_id) {
    return commit_id.empty() ? std::string() : project_link(clone_url, "commits/" + commit_id);
}

std::string file_link(const std::string& clone_url, const std::string& path) {
    return project_link(clone_url, path.empty() ? "files" : "file/" + encode_path(path));
}

std::string changes_link(const std::string& clone_url) {
    return project_link(clone_url, "changes");
}

std::string merge_request_link(const std::string& clone_url, long long number) {
    return project_link(clone_url, number > 0 ? "merge-requests/" + std::to_string(number) : "merge-requests");
}

}  // namespace nipa::history
