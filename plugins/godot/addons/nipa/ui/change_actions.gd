@tool
extends Node

# Confirms and runs what the FileSystem menu, Shelves tab and History tab start:
# stage, unstage, restore, shelve and revert.

signal refused(text: String)
signal conflicts_requested

const ShelveDialog := preload("res://addons/nipa/ui/shelve_dialog.gd")
const LIST_LIMIT := 10
const STAGED_AREA := 1
const DELETED_CHANGE := 3
const MODIFIED_CHANGE := 1

var session: Object
# Asks to save the open scenes, then calls its argument.
var ask_save := func(action: Callable) -> void: action.call()

var _restore_dialog: ConfirmationDialog
var _restore_paths := PackedStringArray()
var _shelve_dialog: ConfirmationDialog
var _revert_dialog: ConfirmationDialog
var _revert_commit := {}


static func path_list(paths: PackedStringArray) -> String:
	var shown := paths.slice(0, LIST_LIMIT)
	if paths.size() > LIST_LIMIT:
		shown.append("... and %d more" % (paths.size() - LIST_LIMIT))
	return "\n".join(shown)


static func restore_text(paths: PackedStringArray) -> String:
	return "Discard the local changes to %d file(s), unsaved edits in open scenes included?\n%s\n\nThis cannot be undone." % [
		paths.size(), path_list(paths)]


static func shelf_name(now: Dictionary) -> String:
	return "Shelf %04d-%02d-%02d %02d:%02d" % [now.year, now.month, now.day, now.hour, now.minute]


static func pending_text(pending: String) -> String:
	match pending:
		"":
			return ""
		"shelf":
			return "A shelf apply is waiting: resolve its conflicts or abort it first."
	return "A %s is in progress: finish or abort it first." % pending


# Why changes cannot be shelved now; empty when they can.
static func shelve_blocked(head: Dictionary, paths: PackedStringArray) -> String:
	var pending := pending_text(head.get("pending", ""))
	if not pending.is_empty():
		return pending
	return "There are no changes to shelve." if paths.is_empty() else ""


# Why `commit` cannot be reverted now; empty when it can.
static func revert_blocked(head: Dictionary, commit: Dictionary, entries: Array) -> String:
	if commit.is_empty():
		return "Select a commit to revert."
	if head.get("detached", false):
		return "Switch back to a branch to revert (checked out at %s)." % head.get("head_name", "")
	var pending := pending_text(head.get("pending", ""))
	if not pending.is_empty():
		return pending
	if commit.get("merge", false):
		return "Reverting a merge commit needs the command line: nipa revert --mainline 1 (or 2) %s" % commit.get("id", "")
	for entry in entries:
		if entry.get("area", 0) == STAGED_AREA:
			return "Commit or unstage your staged changes first."
	return ""


static func locally_changed(entries: Array) -> PackedStringArray:
	var out := PackedStringArray()
	for entry in entries:
		if entry.get("change", 0) in [MODIFIED_CHANGE, DELETED_CHANGE]:
			out.append(entry.get("path", ""))
	return out


static func revert_text(commit: Dictionary, branch: String, changed: PackedStringArray) -> String:
	var title := String(commit.get("message", "")).strip_edges().get_slice("\n", 0)
	var text := "Revert %s \"%s\"?\n\nThis pushes a new commit to %s on the server that undoes it; the history is kept." % [
		commit.get("id", ""), title, branch]
	text += "\n\nLocal changes to files this commit touched are overwritten: commit or shelve them first."
	if not changed.is_empty():
		text += "\nLocally changed now:\n%s" % path_list(changed)
	return text


func _init() -> void:
	_restore_dialog = ConfirmationDialog.new()
	_restore_dialog.title = "Restore files"
	_restore_dialog.ok_button_text = "Discard changes"
	_restore_dialog.confirmed.connect(_on_restore_confirmed)
	add_child(_restore_dialog)
	_shelve_dialog = ShelveDialog.new()
	_shelve_dialog.shelve_requested.connect(_on_shelve_confirmed)
	add_child(_shelve_dialog)
	_revert_dialog = ConfirmationDialog.new()
	_revert_dialog.title = "Revert commit"
	_revert_dialog.ok_button_text = "Revert"
	_revert_dialog.confirmed.connect(_on_revert_confirmed)
	add_child(_revert_dialog)


func is_open() -> bool:
	return session != null and session.is_open()


# A FileSystem menu action on the changed paths it applies to.
func run(action: String, clone_paths: PackedStringArray) -> void:
	if not is_open():
		refused.emit("Not connected.")
		return
	match action:
		"stage":
			session.request_stage(clone_paths, PackedStringArray())
		"unstage":
			session.request_stage(PackedStringArray(), clone_paths)
		"restore":
			_ask_restore(clone_paths)
		"shelve":
			ask_shelve(clone_paths)


func _ask_restore(clone_paths: PackedStringArray) -> void:
	if clone_paths.is_empty():
		refused.emit("There are no changes to restore.")
		return
	_restore_paths = clone_paths
	_restore_dialog.dialog_text = restore_text(clone_paths)
	_restore_dialog.popup_centered()
	_restore_dialog.get_cancel_button().grab_focus()


func _on_restore_confirmed() -> void:
	if is_open():
		session.request_restore(_restore_paths)
	_restore_paths = PackedStringArray()


# Shelves every change of the clone unless the user unchecks some.
func ask_shelve_all() -> void:
	if not is_open():
		refused.emit("Not connected.")
		return
	ask_shelve(session.select_changes(PackedStringArray([""])).get("shelve", PackedStringArray()))


func ask_shelve(clone_paths: PackedStringArray) -> void:
	var blocked := shelve_blocked(session.get_head(), clone_paths)
	if not blocked.is_empty():
		refused.emit(blocked)
		return
	_shelve_dialog.open(clone_paths, shelf_name(Time.get_datetime_dict_from_system()))


func _on_shelve_confirmed(shelf: String, clone_paths: PackedStringArray) -> void:
	ask_save.call(func():
		if not is_open():
			return
		var blocked := shelve_blocked(session.get_head(), clone_paths)
		if blocked.is_empty():
			_report_refusal(session.request_shelve(shelf, clone_paths))
		else:
			refused.emit(blocked))


func _revert_refusal(commit: Dictionary) -> String:
	if not is_open():
		return "Not connected."
	return revert_blocked(session.get_head(), commit, session.get_status_entries())


func ask_revert(commit: Dictionary) -> void:
	var blocked := _revert_refusal(commit)
	if not blocked.is_empty():
		refused.emit(blocked)
		return
	_revert_commit = commit
	var changed := locally_changed(session.get_status_entries())
	_revert_dialog.dialog_text = revert_text(commit, session.get_head().get("branch", ""), changed)
	_revert_dialog.popup_centered()
	if not changed.is_empty():
		_revert_dialog.get_cancel_button().grab_focus()


func _on_revert_confirmed() -> void:
	ask_save.call(_revert.bind(_revert_commit))
	_revert_commit = {}


func _revert(commit: Dictionary) -> void:
	var blocked := _revert_refusal(commit)
	if not blocked.is_empty():
		refused.emit(blocked)
		return
	var request: RefCounted = session.request_revert(commit.get("id", ""))
	if request.is_done():
		_report_refusal(request)
		return
	await request.completed
	if request.is_ok() and not request.get_result().get("revert", {}).get("conflicts", []).is_empty():
		conflicts_requested.emit()


# A request refused before it was queued reports no op_finished, so nothing else would show it.
func _report_refusal(request: RefCounted) -> void:
	if request.is_done() and not request.is_ok():
		refused.emit(request.get_message())
