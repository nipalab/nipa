@tool
extends VBoxContainer

signal reconnect_requested
signal conflicts_requested
signal setup_requested

const DATA_OPS := ["conflicts", "merge-godot", "merge-tool", "history", "preview", "resolve", "setup", "sync-plan",
	"shelves", "lock-request"]
const SYNC_OPS := ["update", "switch"]
const SYNC_GUARD_LIST := 10
const SYNC_RUN := "run"
const SYNC_CONFIRM := "confirm"
const SYNC_UNCHECKED := "unchecked"
const SYNC_STOP := "stop"
const SYNC_CANCELLED_MESSAGES := ["cancelled", "session stopped", "session is not open"]

var _pending_action: Callable
var _commit_message := ""
var _commit_paths := PackedStringArray()
var _reload_path := ""
var _sidecar_paths := PackedStringArray()
var _active_ops := {}
var _guard_action: Callable
var _guard_label := ""
var _guard_paths := PackedStringArray()
var _shelve_dialog: ConfirmationDialog
var _unchecked_dialog: ConfirmationDialog
var _review_number := 0  # the one request waiting when it was announced, 0 for the list

@onready var _state_label: Label = $Header/StateLabel
@onready var _reconnect_button: Button = $Header/ReconnectButton
@onready var _branch_label: Label = $BranchLabel
@onready var _out_of_date: HBoxContainer = $OutOfDate
@onready var _out_of_date_label: Label = $OutOfDate/OutOfDateLabel
@onready var _update_button: Button = $OutOfDate/UpdateButton
@onready var _reviews: HBoxContainer = $Reviews
@onready var _reviews_label: Label = $Reviews/ReviewsLabel
@onready var _reviews_button: Button = $Reviews/ReviewsButton
@onready var _op_label: Label = $OpLabel
@onready var _op_progress: ProgressBar = $OpProgress
@onready var _outside_note: Label = $OutsideNote
@onready var _open_desktop_button: Button = $OpenDesktopButton
@onready var _save_dialog: ConfirmationDialog = $SaveDialog
@onready var _locks_label: Label = $LocksLabel
@onready var _lock_commit_dialog: ConfirmationDialog = $LockCommitDialog
@onready var _reload_dialog: ConfirmationDialog = $ReloadDialog
@onready var _ref_picker: OptionButton = $Refs/RefPicker
@onready var _merge_button: Button = $Refs/MergeButton
@onready var _detached_banner: HBoxContainer = $DetachedBanner
@onready var _detached_label: Label = $DetachedBanner/DetachedLabel
@onready var _back_button: Button = $DetachedBanner/BackButton
@onready var _pending_banner: VBoxContainer = $PendingBanner
@onready var _pending_label: Label = $PendingBanner/PendingLabel
@onready var _conflicts_button: Button = $PendingBanner/Buttons/ConflictsButton
@onready var _finish_button: Button = $PendingBanner/Buttons/FinishButton
@onready var _continue_button: Button = $PendingBanner/Buttons/ContinueButton
@onready var _skip_button: Button = $PendingBanner/Buttons/SkipButton
@onready var _abort_button: Button = $PendingBanner/Buttons/AbortButton
@onready var _merge_dialog: ConfirmationDialog = $MergeDialog
@onready var _branch_picker: OptionButton = $MergeDialog/Body/BranchPicker
@onready var _sidecar_banner: VBoxContainer = $SidecarBanner
@onready var _sidecar_label: Label = $SidecarBanner/SidecarLabel
@onready var _stage_sidecars_button: Button = $SidecarBanner/Buttons/StageSidecarsButton
@onready var _setup_button: Button = $SidecarBanner/Buttons/SetupButton

var _session: Object


func _ready() -> void:
	_reconnect_button.pressed.connect(_on_reconnect_pressed)
	_update_button.pressed.connect(request_update)
	_reviews_button.pressed.connect(_on_reviews_pressed)
	_open_desktop_button.pressed.connect(_on_open_desktop_pressed)
	_save_dialog.confirmed.connect(_on_save_confirmed)
	_lock_commit_dialog.confirmed.connect(_on_lock_commit_confirmed)
	_reload_dialog.confirmed.connect(_on_reload_confirmed)
	_ref_picker.item_selected.connect(_on_ref_selected)
	_merge_button.pressed.connect(_on_merge_pressed)
	_merge_dialog.confirmed.connect(_on_merge_confirmed)
	_back_button.pressed.connect(_on_back_pressed)
	_conflicts_button.pressed.connect(func(): conflicts_requested.emit())
	_finish_button.pressed.connect(_on_finish_pressed)
	_continue_button.pressed.connect(_on_revert_step.bind("continue"))
	_skip_button.pressed.connect(_on_revert_step.bind("skip"))
	_abort_button.pressed.connect(_on_abort_pressed)
	_stage_sidecars_button.pressed.connect(_on_stage_sidecars_pressed)
	_setup_button.pressed.connect(func(): setup_requested.emit())
	_shelve_dialog = ConfirmationDialog.new()
	_shelve_dialog.title = "Local changes would be replaced"
	_shelve_dialog.ok_button_text = "Shelve and continue"
	_shelve_dialog.confirmed.connect(_on_shelve_confirmed)
	_shelve_dialog.canceled.connect(_on_shelve_canceled)
	add_child(_shelve_dialog)
	_unchecked_dialog = ConfirmationDialog.new()
	_unchecked_dialog.title = "Could not check local changes"
	_unchecked_dialog.ok_button_text = "Continue anyway"
	_unchecked_dialog.confirmed.connect(_on_unchecked_confirmed)
	_unchecked_dialog.canceled.connect(_on_shelve_canceled)
	add_child(_unchecked_dialog)
	_session = Engine.get_singleton("Nipa") if Engine.has_singleton("Nipa") else null
	if _session:
		_session.connected.connect(_on_connected)
		_session.disconnected.connect(_on_disconnected)
		_session.status_changed.connect(_on_status_changed)
		_session.branches_changed.connect(_refresh_branch)
		_session.op_progress.connect(_on_op_progress)
		_session.op_queued.connect(_on_op_queued)
		_session.op_finished.connect(_on_op_finished)
		_session.activity_summary.connect(_on_activity_summary)
		_session.notice.connect(_on_notice)
		_session.review_requested.connect(_on_review_requested)
		_session.locks_changed.connect(_on_locks_changed)
		_session.commit_locks_needed.connect(_on_commit_locks_needed)
		_session.tags_changed.connect(_refresh_refs)
		_session.conflicts_changed.connect(_refresh_banners)
		_session.warnings_changed.connect(_refresh_sidecars)
	_refresh_branch()
	_refresh_locks()
	_refresh_sidecars()


func _exit_tree() -> void:
	if _session == null:
		return
	for pair in [
		[_session.connected, _on_connected],
		[_session.disconnected, _on_disconnected],
		[_session.status_changed, _on_status_changed],
		[_session.branches_changed, _refresh_branch],
		[_session.op_progress, _on_op_progress],
		[_session.op_queued, _on_op_queued],
		[_session.op_finished, _on_op_finished],
		[_session.activity_summary, _on_activity_summary],
		[_session.notice, _on_notice],
		[_session.review_requested, _on_review_requested],
		[_session.locks_changed, _on_locks_changed],
		[_session.commit_locks_needed, _on_commit_locks_needed],
		[_session.tags_changed, _refresh_refs],
		[_session.conflicts_changed, _refresh_banners],
		[_session.warnings_changed, _refresh_sidecars],
	]:
		if pair[0].is_connected(pair[1]):
			pair[0].disconnect(pair[1])
	_session = null


func request_update() -> void:
	_ask_save_then(func(): _guard_sync("", "", "Update", func(): _session.request_update()))


func request_switch(branch: String) -> void:
	_ask_save_then(func(): _guard_sync(branch, "", "Switch to %s" % branch, func(): _session.request_switch(branch)))


func request_switch_tag(tag: String) -> void:
	_ask_save_then(func(): _guard_sync("", tag, "Check out tag %s" % tag, func(): _session.request_switch_tag(tag)))


static func sync_guard_text(label: String, paths: Array) -> String:
	var shown := PackedStringArray()
	for i in mini(paths.size(), SYNC_GUARD_LIST):
		shown.append(paths[i])
	if paths.size() > SYNC_GUARD_LIST:
		shown.append("... and %d more" % (paths.size() - SYNC_GUARD_LIST))
	return "%s would replace %d local change(s):\n%s\n\nShelve them first? You can apply the shelf again from Nipa > Shelves." % [
		label, paths.size(), "\n".join(shown)]


static func shelf_name(label: String) -> String:
	return "Before %s" % label.to_lower()


static func sync_unchecked_text(label: String, message: String) -> String:
	return "Could not check your local changes before: %s\n%s\n\nIf you continue, local changes may be overwritten." % [
		label, message if not message.is_empty() else "The check did not answer."]


# What to do once the SyncPlan check came back: a failed check asks instead of running,
# a check cancelled by a closing session stops.
static func sync_guard_step(session_open: bool, ok: bool, message: String, paths: Array) -> String:
	if not session_open or (not ok and message in SYNC_CANCELLED_MESSAGES):
		return SYNC_STOP
	if not ok:
		return SYNC_UNCHECKED
	return SYNC_RUN if paths.is_empty() else SYNC_CONFIRM


# Runs `action` unless it would replace local changes; then offers to shelve them first.
# A failed check asks before running, since it could replace changes nobody listed.
func _guard_sync(branch: String, tag: String, label: String, action: Callable) -> void:
	var plan: RefCounted = _session.request_sync_plan(branch, tag)
	if not plan.is_done():
		await plan.completed
	var paths: Array = plan.get_result().get("overwritten", []) if plan.is_ok() else []
	var step := sync_guard_step(_session != null and _session.is_open(), plan.is_ok(), plan.get_message(), paths)
	if step == SYNC_STOP:
		return
	if step == SYNC_RUN:
		action.call()
		return
	_guard_action = action
	_guard_label = label
	if step == SYNC_UNCHECKED:
		_guard_paths = PackedStringArray()
		_unchecked_dialog.dialog_text = sync_unchecked_text(label, plan.get_message())
		_unchecked_dialog.popup_centered()
		_unchecked_dialog.get_cancel_button().grab_focus()
		return
	_guard_paths = PackedStringArray(paths)
	_shelve_dialog.dialog_text = sync_guard_text(label, paths)
	_shelve_dialog.popup_centered()


func _on_unchecked_confirmed() -> void:
	var action := _guard_action
	_guard_action = Callable()
	if _session != null and action.is_valid():
		action.call()


func _on_shelve_confirmed() -> void:
	var action := _guard_action
	var paths := _guard_paths
	_guard_action = Callable()
	_guard_paths = PackedStringArray()
	if _session == null or not action.is_valid():
		return
	var request: RefCounted = _session.request_shelve(shelf_name(_guard_label), paths)
	if request.is_done():
		_toast_refused(request)
		return
	await request.completed
	if request.is_ok():
		action.call()


# A request refused before it was queued (session closed or stopping) reports no op_finished.
func _toast_refused(request: RefCounted) -> void:
	if not request.is_ok() and Engine.is_editor_hint():
		EditorInterface.get_editor_toaster().push_toast(
			"Nipa: %s" % request.get_message(), EditorToaster.SEVERITY_ERROR)


func _on_shelve_canceled() -> void:
	_guard_action = Callable()
	_guard_paths = PackedStringArray()


func _ask_save_then(action: Callable) -> void:
	_pending_action = action
	if EditorInterface.get_open_scenes().is_empty():
		_on_save_confirmed()
	else:
		_save_dialog.popup_centered()


func _on_save_confirmed() -> void:
	if _pending_action.is_valid():
		EditorInterface.save_all_scenes()
		_pending_action.call()
	_pending_action = Callable()


func _on_connected(version: String) -> void:
	_state_label.text = "Connected (daemon %s)" % version
	_reconnect_button.disabled = true
	_refresh_branch()


func _on_disconnected(reason: String) -> void:
	_state_label.text = "Disconnected: %s" % reason
	_reconnect_button.disabled = false


func _on_reconnect_pressed() -> void:
	reconnect_requested.emit()


func _on_status_changed(_paths: PackedStringArray) -> void:
	_refresh_branch()
	var outside: PackedStringArray = _session.get_outside_project_staged() if _session else PackedStringArray()
	_outside_note.visible = not outside.is_empty()
	_outside_note.text = "%d staged file(s) are outside this project and will be committed too." % outside.size()


func _refresh_branch() -> void:
	_branch_label.text = "Branch: %s" % (_session.get_branch_name() if _session and _session.is_open() else "-")
	_refresh_refs()
	_refresh_banners()


# Switcher entries: branches, then tags ("Tag: v1.0"), each {text, kind, name}.
static func ref_items(branches: PackedStringArray, tags: PackedStringArray) -> Array:
	var out := []
	for branch in branches:
		out.append({"text": branch, "kind": "branch", "name": branch})
	for tag in tags:
		out.append({"text": "Tag: %s" % tag, "kind": "tag", "name": tag})
	return out


# What the banners show for a head (get_head) and the conflict set (get_conflicts).
static func banner_state(head: Dictionary, conflicts: Dictionary) -> Dictionary:
	var state := {"detached": head.get("detached", false), "detached_text": "", "pending": head.get("pending", ""),
		"pending_text": "", "can_finish": false}
	if state.detached:
		state.detached_text = "Detached at tag %s. Commits are disabled; switch to a branch to work." % head.get("head_name", "")
	var open: int = conflicts.get("open", 0)
	var conflict_text := "%d conflict(s) left." % open if open > 0 else "All conflicts resolved."
	match state.pending:
		"merge":
			state.pending_text = "Merging %s into %s. %s" % [
				conflicts.get("theirs", {}).get("label", "a branch"), head.get("branch", ""), conflict_text]
		"revert":
			var remaining: int = head.get("pending_remaining", 0)
			state.pending_text = "Revert in progress (%d step(s) left). %s" % [remaining, conflict_text]
		"shelf":
			state.pending_text = "Applying a shelf. %s Resolve each file in Conflicts, or abort." % conflict_text
	state.can_finish = state.pending in ["merge", "revert"] and open == 0
	return state


func _refresh_refs() -> void:
	if _ref_picker == null:
		return
	_ref_picker.clear()
	var open: bool = _session != null and _session.is_open()
	_merge_button.disabled = not open
	if not open:
		return
	var head: Dictionary = _session.get_head()
	var current: String = head.get("head_name", "") if head.get("detached", false) else head.get("branch", "")
	var items := ref_items(_session.get_branch_names(), _session.get_tag_names())
	for i in items.size():
		_ref_picker.add_item(items[i].text)
		_ref_picker.set_item_metadata(i, items[i])
		var kind := "tag" if head.get("detached", false) else "branch"
		if items[i].name == current and items[i].kind == kind:
			_ref_picker.select(i)


func _refresh_banners() -> void:
	if _pending_banner == null:
		return
	var open: bool = _session != null and _session.is_open()
	var state := banner_state(_session.get_head() if open else {}, _session.get_conflicts() if open else {})
	_detached_banner.visible = state.detached
	_detached_label.text = state.detached_text
	_pending_banner.visible = state.pending != ""
	_pending_label.text = state.pending_text
	_finish_button.visible = state.pending == "merge"
	_continue_button.visible = state.pending == "revert"
	_skip_button.visible = state.pending == "revert"
	_finish_button.disabled = not state.can_finish
	_continue_button.disabled = not state.can_finish


func _on_ref_selected(index: int) -> void:
	var item: Dictionary = _ref_picker.get_item_metadata(index)
	var head: Dictionary = _session.get_head() if _session else {}
	if item.kind == "tag":
		if head.get("detached", false) and head.get("head_name", "") == item.name:
			return
		request_switch_tag(item.name)
	elif head.get("detached", false) or head.get("branch", "") != item.name:
		request_switch(item.name)


func _on_merge_pressed() -> void:
	_branch_picker.clear()
	var current: String = _session.get_head().get("branch", "") if _session else ""
	for branch in (_session.get_branch_names() if _session else PackedStringArray()):
		if branch != current:
			_branch_picker.add_item(branch)
	_merge_dialog.get_ok_button().disabled = _branch_picker.item_count == 0
	_merge_dialog.popup_centered()


func _on_merge_confirmed() -> void:
	if _branch_picker.selected < 0:
		return
	var source := _branch_picker.get_item_text(_branch_picker.selected)
	_ask_save_then(func(): _merge(source))


func _merge(source: String) -> void:
	var request: RefCounted = _session.request_merge(source)
	await request.completed
	if request.is_ok() and not request.get_result().get("merge", {}).get("conflicts", []).is_empty():
		conflicts_requested.emit()


func _on_back_pressed() -> void:
	if _session:
		request_switch(_session.get_head().get("branch", ""))


func _on_finish_pressed() -> void:
	if _session == null:
		return
	var conflicts: Dictionary = _session.get_conflicts()
	_session.request_push("Merge branch '%s' into '%s'" % [
		conflicts.get("theirs", {}).get("label", ""), _session.get_head().get("branch", "")])


func _on_revert_step(step: String) -> void:
	if _session == null:
		return
	if step == "continue":
		_ask_save_then(func(): _session.request_revert_continue())
	else:
		_ask_save_then(func(): _session.request_revert_skip())


func _on_abort_pressed() -> void:
	if _session == null:
		return
	var pending: String = _session.get_head().get("pending", "")
	if pending == "revert":
		_ask_save_then(func(): _session.request_revert_abort())
	elif pending == "shelf":
		_ask_save_then(func(): _session.request_shelve_abort())
	else:
		_ask_save_then(func(): _session.request_merge_abort())


func _on_op_queued(id: int, kind: String) -> void:
	if DATA_OPS.has(kind):
		return
	_active_ops[id] = kind
	if _active_ops.size() == 1:
		_op_label.visible = true
		_op_label.text = "Queued: %s" % kind
		_op_progress.visible = false


func _on_op_progress(id: int, phase: String, done: int, total: int) -> void:
	if not _active_ops.has(id):
		return
	_op_label.visible = true
	_op_label.text = phase
	_op_progress.visible = total > 0
	_op_progress.value = float(done) / float(total) if total > 0 else 0.0


func _on_op_finished(id: int, ok: bool, _message: String, _paths: PackedStringArray) -> void:
	var kind: String = _active_ops.get(id, "")
	_active_ops.erase(id)
	if ok and SYNC_OPS.has(kind):
		_out_of_date.visible = false
	if _active_ops.is_empty():
		_op_label.visible = false
		_op_progress.visible = false
	else:
		_op_label.text = "Queued: %s" % _active_ops.values()[0]
		_op_progress.visible = false
	_refresh_branch()


func _on_activity_summary(incoming: int, review_requests: int, error: String) -> void:
	if review_requests != 1:
		_review_number = 0
	_reviews.visible = review_requests > 0
	_reviews_label.text = "%d merge request(s) waiting for your review." % review_requests
	_out_of_date.visible = incoming > 0
	_out_of_date_label.text = "%d new commit(s) on this branch." % incoming
	if not error.is_empty():
		_out_of_date_label.text += " (%s)" % error


# "Review requested: #12 Fix the door (by Ann)"; the daemon may not name the actor.
static func review_text(number: int, title: String, actor: String) -> String:
	var text := "Review requested: #%d %s" % [number, title]
	return text + " (by %s)" % actor if not actor.is_empty() else text


# The daemon sends each request once per connection, after a baseline of those already waiting.
func _on_review_requested(number: int, title: String, actor: String) -> void:
	_review_number = number
	_on_notice("%s. Open it from the Nipa dock." % review_text(number, title, actor))


func _on_reviews_pressed() -> void:
	if _session and _session.is_open():
		var link: String = _session.get_merge_request_link(_review_number)
		if not link.is_empty():
			OS.shell_open(link)


func _on_notice(text: String) -> void:
	EditorInterface.get_editor_toaster().push_toast(text, EditorToaster.SEVERITY_INFO)


func _on_open_desktop_pressed() -> void:
	if _session and _session.is_open():
		var link: String = _session.get_changes_link()
		if link.is_empty():
			_on_notice("No Nipa Desktop link for this clone.")
		else:
			OS.shell_open(link)


# The sidecar banner for get_sidecar_warnings(): {visible, text, stage_paths}.
static func sidecar_banner(warnings: Array) -> Dictionary:
	var paths := PackedStringArray()
	for warning in warnings:
		if warning.get("stageable", false) and not paths.has(warning.get("path", "")):
			paths.append(warning.get("path", ""))
	var text := ""
	if not warnings.is_empty():
		var first: Dictionary = warnings[0]
		text = "%d sidecar warning(s). %s %s" % [warnings.size(), first.get("path", ""), first.get("message", "")]
	return {"visible": not warnings.is_empty(), "text": text, "stage_paths": paths}


func _refresh_sidecars() -> void:
	var state := sidecar_banner(_session.get_sidecar_warnings() if _session and _session.is_open() else [])
	_sidecar_banner.visible = state.visible
	_sidecar_label.text = state.text
	_stage_sidecars_button.visible = not state.stage_paths.is_empty()
	_sidecar_paths = state.stage_paths


func _on_stage_sidecars_pressed() -> void:
	if _session and not _sidecar_paths.is_empty():
		_session.request_stage(_sidecar_paths, PackedStringArray())


static func locks_summary(locks: Array) -> String:
	var mine := 0
	for lock in locks:
		if lock.get("mine", false):
			mine += 1
	return "Locks: %d yours, %d by others" % [mine, locks.size() - mine]


func _refresh_locks() -> void:
	var locks: Array = _session.get_locks() if _session and _session.is_open() else []
	_locks_label.text = locks_summary(locks)


func _on_locks_changed(_paths: PackedStringArray) -> void:
	_refresh_locks()


func _on_commit_locks_needed(message: String, paths: PackedStringArray) -> void:
	_commit_message = message
	_commit_paths = paths
	_lock_commit_dialog.dialog_text = "%d changed file(s) need a lock before they can be committed:\n%s" % [
		paths.size(), "\n".join(paths)]
	_lock_commit_dialog.ok_button_text = "Lock %d file(s) and commit" % paths.size()
	_lock_commit_dialog.popup_centered()


func _on_lock_commit_confirmed() -> void:
	if _session == null or _commit_paths.is_empty():
		return
	var message := _commit_message
	var request: RefCounted = _session.request_lock(_commit_paths)
	_commit_paths = PackedStringArray()
	await request.completed
	if request.is_ok() and _session:
		_session.request_push(message)


func offer_reload(res_path: String, holder: String) -> void:
	_reload_path = res_path
	_reload_dialog.dialog_text = "%s is locked by %s, your changes cannot be pushed.\nReload it from disk?" % [
		res_path.get_file(), holder]
	_reload_dialog.popup_centered()


func _on_reload_confirmed() -> void:
	if not _reload_path.is_empty():
		EditorInterface.reload_scene_from_path(_reload_path)
	_reload_path = ""
