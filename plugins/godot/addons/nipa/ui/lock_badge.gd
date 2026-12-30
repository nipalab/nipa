@tool
extends HBoxContainer

signal release_requested(clone_path: String, holder: String)

const ASK := "Ask to release"
const EXPIRY_TICK_SEC := 30.0

var clone_path := ""
var _session: Object
var _expiry_timer: Timer

@onready var _label: Label = $StateLabel
@onready var _button: Button = $ActionButton
@onready var _renew_button: Button = $RenewButton


static func describe(info: Dictionary) -> String:
	var expiry: String = info.get("expiry", "")
	var suffix := "" if expiry.is_empty() else ", " + expiry
	match info.get("state", "free"):
		"mine":
			return "Locked by you" + suffix
		"theirs":
			return "Locked by %s" % info.get("holder", "") + suffix
	return "Not locked"


static func action_for(info: Dictionary) -> String:
	match info.get("state", "free"):
		"mine":
			return "Unlock"
		"free":
			return "Lock"
		"theirs":
			return ASK
	return ""


func _enter_tree() -> void:
	_session = Engine.get_singleton("Nipa") if Engine.has_singleton("Nipa") else null
	if _session and not _session.locks_changed.is_connected(_on_locks_changed):
		_session.locks_changed.connect(_on_locks_changed)


func _exit_tree() -> void:
	if _session and _session.locks_changed.is_connected(_on_locks_changed):
		_session.locks_changed.disconnect(_on_locks_changed)
	_session = null


func _ready() -> void:
	_button.pressed.connect(_on_pressed)
	_renew_button.pressed.connect(_on_renew_pressed)
	_expiry_timer = Timer.new()
	_expiry_timer.wait_time = EXPIRY_TICK_SEC
	_expiry_timer.timeout.connect(refresh)
	add_child(_expiry_timer)
	refresh()


func set_res_path(res_path: String) -> void:
	var session: Object = Engine.get_singleton("Nipa") if Engine.has_singleton("Nipa") else null
	clone_path = session.to_clone_path(res_path) if session and not res_path.is_empty() else ""
	refresh()


func refresh() -> void:
	if not is_node_ready():
		return
	var info := {}
	if _session and _session.is_open() and not clone_path.is_empty():
		info = _session.get_lock_info(clone_path)
	visible = not info.is_empty() and (info.get("relevant", false) or info.get("state", "free") != "free")
	_label.text = describe(info)
	_button.text = action_for(info)
	_button.visible = not _button.text.is_empty()
	_renew_button.visible = info.get("renewable", false)
	_tick_expiry(info.get("expires_at", 0) > 0)


# Only a lock that expires needs its time left repainted.
func _tick_expiry(wanted: bool) -> void:
	if _expiry_timer == null or not _expiry_timer.is_inside_tree():
		return
	if not wanted:
		_expiry_timer.stop()
	elif _expiry_timer.is_stopped():
		_expiry_timer.start()


func _on_locks_changed(_paths: PackedStringArray) -> void:
	refresh()


func _on_renew_pressed() -> void:
	if _session and not clone_path.is_empty():
		_session.request_lock_renew(PackedStringArray([clone_path]))


func _on_pressed() -> void:
	if _session == null or clone_path.is_empty():
		return
	if _button.text == ASK:
		release_requested.emit(clone_path, _session.get_lock_info(clone_path).get("holder", ""))
	elif _button.text == "Unlock":
		_session.request_unlock(PackedStringArray([clone_path]), false)
	else:
		_session.request_lock(PackedStringArray([clone_path]))
