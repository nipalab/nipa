package suite_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func runJSONInto(cwd string, out any, args ...string) commandResult {
	GinkgoHelper()
	res := runNipa(cwd, args...)
	Expect(res.ExitCode).To(Equal(0), res.Output())
	Expect(json.Unmarshal([]byte(res.Stdout), out)).To(Succeed(), "stdout: %s", res.Stdout)
	return res
}

func runJSONIntoAs(id *identity, cwd string, out any, args ...string) commandResult {
	GinkgoHelper()
	res := runNipaAs(id, cwd, args...)
	Expect(res.ExitCode).To(Equal(0), res.Output())
	Expect(json.Unmarshal([]byte(res.Stdout), out)).To(Succeed(), "stdout: %s", res.Stdout)
	return res
}

type statusJSON struct {
	Branch string `json:"branch"`
	Root   string `json:"root"`
	Head   *struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"head"`
	Staged    []string `json:"staged"`
	Deleted   []string `json:"deleted"`
	Modified  []string `json:"modified"`
	Untracked []string `json:"untracked"`
	Missing   []string `json:"missing"`
	Conflicts []string `json:"conflicts"`
}

type currentBranchJSON struct {
	Branch string `json:"branch"`
}

type branchesJSON struct {
	Current  string `json:"current"`
	Branches []struct {
		Name      string `json:"name"`
		Current   bool   `json:"current"`
		Default   bool   `json:"default"`
		Protected bool   `json:"protected"`
		CommitID  string `json:"commit_id"`
	} `json:"branches"`
}

type logJSON struct {
	Commits []struct {
		ID          string   `json:"id"`
		Hash        string   `json:"hash"`
		Message     string   `json:"message"`
		AuthorName  string   `json:"author_name"`
		AuthorEmail string   `json:"author_email"`
		CreatedAt   string   `json:"created_at"`
		ParentIDs   []string `json:"parent_ids"`
		IssueKeys   []struct {
			Key string `json:"key"`
			URL string `json:"url"`
		} `json:"issue_keys"`
	} `json:"commits"`
}

type planJSON struct {
	Kind         string   `json:"kind"`
	UpToDate     bool     `json:"up_to_date"`
	FastForward  bool     `json:"fast_forward"`
	SourceBranch string   `json:"source_branch"`
	Targets      []string `json:"targets"`
	Conflicts    []string `json:"conflicts"`
	Changes      []struct {
		Path      string `json:"path"`
		Status    string `json:"status"`
		Binary    bool   `json:"binary"`
		SizeBytes int64  `json:"size_bytes"`
	} `json:"changes"`
	UploadObjects int   `json:"upload_objects"`
	UploadBytes   int64 `json:"upload_bytes"`
}

type tagsJSON struct {
	Tags []struct {
		Name      string `json:"name"`
		CommitID  string `json:"commit_id"`
		Message   string `json:"message"`
		CreatedAt string `json:"created_at"`
	} `json:"tags"`
}

type locksJSON struct {
	LockScope string `json:"lock_scope"`
	Locks     []struct {
		Path               string `json:"path"`
		Scope              string `json:"scope"`
		Branch             string `json:"branch"`
		HeldBy             string `json:"held_by"`
		HeldByName         string `json:"held_by_name"`
		MergeRequestNumber *int64 `json:"merge_request_number"`
		Requests           []struct {
			Requester string `json:"requester"`
			Message   string `json:"message"`
		} `json:"requests"`
	} `json:"locks"`
}

type mergeRequestsJSON struct {
	MergeRequests []struct {
		ID           string `json:"id"`
		Number       int64  `json:"number"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Status       string `json:"status"`
		Draft        bool   `json:"draft"`
		CreatedBy    string `json:"created_by"`
		Review       *struct {
			Approvals        int `json:"approvals"`
			ChangesRequested int `json:"changes_requested"`
		} `json:"review"`
	} `json:"merge_requests"`
	NextCursor string `json:"next_cursor"`
}

type mergeRequestViewJSON struct {
	MergeRequest struct {
		Number int64  `json:"number"`
		Status string `json:"status"`
		Draft  bool   `json:"draft"`
	} `json:"merge_request"`
	Mergeability *struct {
		Status    string `json:"status"`
		BlockedBy string `json:"blocked_by"`
	} `json:"mergeability"`
	Reviews []struct {
		State string `json:"state"`
	} `json:"reviews"`
	Commits []struct {
		Message string `json:"message"`
	} `json:"commits"`
}

type mergeRequestDiffJSON struct {
	Files []struct {
		Path      string   `json:"path"`
		Status    string   `json:"status"`
		Additions int64    `json:"additions"`
		Patch     []string `json:"patch"`
	} `json:"files"`
}

type mergeRequestThreadsJSON struct {
	Threads []struct {
		ID       string `json:"id"`
		FilePath string `json:"file_path"`
		OldLine  *int64 `json:"old_line"`
		NewLine  *int64 `json:"new_line"`
		Side     string `json:"side"`
		Resolved bool   `json:"resolved"`
		Comments []struct {
			ID   string `json:"id"`
			Body string `json:"body"`
		} `json:"comments"`
	} `json:"threads"`
}

type mergeRequestChecksJSON struct {
	Checks []struct {
		Name       string `json:"name"`
		State      string `json:"state"`
		DetailsURL string `json:"details_url"`
	} `json:"checks"`
}

type mergeRequestTimelineJSON struct {
	Timeline []struct {
		Kind string `json:"kind"`
	} `json:"timeline"`
}

type diffJSON struct {
	Changes []struct {
		Path    string `json:"path"`
		OldPath string `json:"old_path"`
		Status  string `json:"status"`
		Binary  bool   `json:"binary"`
		Hunks   []struct {
			OldStart int `json:"old_start"`
			OldLines int `json:"old_lines"`
			NewStart int `json:"new_start"`
			NewLines int `json:"new_lines"`
			Lines    []struct {
				Kind string `json:"kind"`
				Old  int    `json:"old"`
				New  int    `json:"new"`
				Text string `json:"text"`
			} `json:"lines"`
		} `json:"hunks"`
	} `json:"changes"`
}
