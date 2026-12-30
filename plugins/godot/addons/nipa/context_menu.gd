@tool
extends EditorContextMenuPlugin

signal history_requested(clone_path: String)
signal compare_requested(old_ref: Dictionary, new_ref: Dictionary, title: String)
signal change_requested(action: String, clone_paths: PackedStringArray)
signal release_request_requested(clone_paths: PackedStringArray, holders: Dictionary)

const LOCK := "Nipa: Lock"
const UNLOCK := "Nipa: Unlock"
const ASK := "Nipa: Ask to release..."
const WATCH := "Nipa: Notify me when free"
const UNWATCH := "Nipa: Stop notifying when free"
const HISTORY := "Nipa: History"
const COMPARE := "Nipa: Compare with last pushed"
const OPEN := "Nipa: Open in Nipa Desktop"
# Menu entry of each select_changes() list, in menu order.
const CHANGE_ENTRIES := {
	"stage": "Nipa: Stage",
	"unstage": "Nipa: Unstage",
	"restore": "Nipa: Restore...",
	"shelve": "Nipa: Shelve...",
}
const IMAGE_EXTENSIONS := ["png", "jpg", "jpeg", "webp", "bmp", "tga", "exr", "hdr", "dds", "ktx2", "psd", "svg"]

var slot := CONTEXT_SLOT_FILESYSTEM
var watches: RefCounted

var _clone_paths := PackedStringArray()
var _infos: Array = []


static func entries_for(infos: Array) -> PackedStringArray:
	var out := PackedStringArray()
	var holders := PackedStringArray()
	for info in infos:
		match info.get("state", "free"):
			"free":
				if not out.has(LOCK):
					out.append(LOCK)
			"mine":
				if not out.has(UNLOCK):
					out.append(UNLOCK)
			"theirs":
				var holder: String = info.get("holder", "")
				if not holders.has(holder):
					holders.append(holder)
	for holder in holders:
		out.append("Nipa: Locked by %s" % holder)
	return out


# Ask/watch entries for the selected files someone else holds.
static func theirs_entries(theirs_paths: PackedStringArray, watched: PackedStringArray) -> PackedStringArray:
	var out := PackedStringArray()
	if theirs_paths.is_empty():
		return out
	out.append(ASK)
	var all_watched := true
	for path in theirs_paths:
		if not watched.has(path):
			all_watched = false
	out.append(UNWATCH if all_watched else WATCH)
	return out


# History and compare entries for a single selected file (FileSystem dock only).
static func file_entries(paths: PackedStringArray) -> PackedStringArray:
	var out := PackedStringArray()
	if paths.size() != 1 or paths[0].ends_with("/"):
		return out
	out.append(HISTORY)
	if IMAGE_EXTENSIONS.has(paths[0].get_extension().to_lower()):
		out.append(COMPARE)
	return out


# The actions of CHANGE_ENTRIES that have something to act on in a select_changes() result.
static func change_actions(selection: Dictionary) -> PackedStringArray:
	var out := PackedStringArray()
	for action in CHANGE_ENTRIES:
		if not selection.get(action, PackedStringArray()).is_empty():
			out.append(action)
	return out


func _popup_menu(paths: PackedStringArray) -> void:
	var session := _session()
	_clone_paths = PackedStringArray()
	_infos = []
	if session == null or not session.is_open():
		return
	for path in paths:
		var clone_path: String = session.to_clone_path(path)
		_clone_paths.append(clone_path)
		_infos.append(session.get_lock_info(clone_path))
	if slot == CONTEXT_SLOT_FILESYSTEM:
		var selection: Dictionary = session.select_changes(_clone_paths)
		for action in change_actions(selection):
			add_context_menu_item(CHANGE_ENTRIES[action], _on_change.bind(action, selection[action]))
	for entry in entries_for(_infos):
		match entry:
			LOCK:
				add_context_menu_item(entry, _on_lock)
			UNLOCK:
				add_context_menu_item(entry, _on_unlock)
			_:
				add_context_menu_item(entry, _on_locked_by)
	var watched: PackedStringArray = watches.paths() if watches else PackedStringArray()
	for entry in theirs_entries(_paths_in("theirs"), watched):
		match entry:
			ASK:
				add_context_menu_item(entry, _on_ask)
			WATCH:
				add_context_menu_item(entry, _on_watch)
			UNWATCH:
				add_context_menu_item(entry, _on_unwatch)
	if slot != CONTEXT_SLOT_FILESYSTEM:
		return
	for entry in file_entries(paths):
		add_context_menu_item(entry, _on_history if entry == HISTORY else _on_compare)
	if paths.size() == 1 and not session.get_file_link(_clone_paths[0]).is_empty():
		add_context_menu_item(OPEN, _on_open)


func _session() -> Object:
	return Engine.get_singleton("Nipa") if Engine.has_singleton("Nipa") else null


func _paths_in(state: String) -> PackedStringArray:
	var out := PackedStringArray()
	for i in _clone_paths.size():
		if _infos[i].get("state", "free") == state:
			out.append(_clone_paths[i])
	return out


func _on_change(_arg: Variant, action: String, clone_paths: PackedStringArray) -> void:
	change_requested.emit(action, clone_paths)


func _on_open(_arg: Variant) -> void:
	var session := _session()
	if session and _clone_paths.size() == 1:
		OS.shell_open(session.get_file_link(_clone_paths[0]))


func _on_lock(_arg: Variant) -> void:
	var session := _session()
	if session:
		session.request_lock(_paths_in("free"))


func _on_unlock(_arg: Variant) -> void:
	var session := _session()
	if session:
		session.request_unlock(_paths_in("mine"), false)


func _on_locked_by(_arg: Variant) -> void:
	var lines := PackedStringArray()
	for i in _clone_paths.size():
		if _infos[i].get("state", "free") == "theirs":
			lines.append("%s is locked by %s" % [_clone_paths[i], _infos[i].get("holder", "")])
	EditorInterface.get_editor_toaster().push_toast("\n".join(lines), EditorToaster.SEVERITY_WARNING)


func _theirs_holders() -> Dictionary:
	var out := {}
	for i in _clone_paths.size():
		if _infos[i].get("state", "free") == "theirs":
			out[_clone_paths[i]] = _infos[i].get("holder", "")
	return out


func _on_ask(_arg: Variant) -> void:
	release_request_requested.emit(_paths_in("theirs"), _theirs_holders())


func _on_watch(_arg: Variant) -> void:
	if watches:
		for path in _paths_in("theirs"):
			watches.watch(path)


func _on_unwatch(_arg: Variant) -> void:
	if watches:
		for path in _paths_in("theirs"):
			watches.unwatch(path)


func _on_history(_arg: Variant) -> void:
	if _clone_paths.size() == 1:
		history_requested.emit(_clone_paths[0])


func _on_compare(_arg: Variant) -> void:
	if _clone_paths.size() == 1:
		var path := _clone_paths[0]
		compare_requested.emit({"source": "snapshot", "path": path}, {"source": "working", "path": path},
			"%s: last pushed vs working copy" % path)
