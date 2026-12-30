extends GdUnitTestSuite

const ChangeActions := preload("res://addons/nipa/ui/change_actions.gd")
const ShelveDialog := preload("res://addons/nipa/ui/shelve_dialog.gd")
const ContextMenu := preload("res://addons/nipa/context_menu.gd")
const Dock := preload("res://addons/nipa/ui/dock.gd")


class FakeRequest:
	extends RefCounted
	signal completed(ok: bool, message: String)
	var done := false
	var ok := false
	var message := ""
	var result := {}

	func is_done() -> bool:
		return done

	func is_ok() -> bool:
		return ok

	func get_message() -> String:
		return message

	func get_result() -> Dictionary:
		return result

	func finish(value: Dictionary) -> void:
		done = true
		ok = true
		result = value
		completed.emit(true, "")


class FakeSession:
	extends RefCounted
	var open := true
	var head := {"branch": "main", "pending": "", "detached": false}
	var entries := []
	var changes := {}
	var calls := []
	var request := FakeRequest.new()

	func is_open() -> bool:
		return open

	func get_head() -> Dictionary:
		return head

	func get_status_entries() -> Array:
		return entries

	func select_changes(paths: PackedStringArray) -> Dictionary:
		calls.append(["select", paths])
		return changes

	func request_stage(add: PackedStringArray, unstage: PackedStringArray) -> RefCounted:
		calls.append(["stage", add, unstage])
		return request

	func request_restore(paths: PackedStringArray) -> RefCounted:
		calls.append(["restore", paths])
		return request

	func request_shelve(shelf: String, paths: PackedStringArray) -> RefCounted:
		calls.append(["shelve", shelf, paths])
		return request

	func request_revert(target: String) -> RefCounted:
		calls.append(["revert", target])
		return request


var _actions: Node
var _session: FakeSession
var _refusals: Array


func before_test() -> void:
	_actions = ChangeActions.new()
	add_child(_actions)
	_session = FakeSession.new()
	_actions.session = _session
	_refusals = []
	_actions.refused.connect(func(text: String): _refusals.append(text))


func after_test() -> void:
	_actions.session = null
	remove_child(_actions)
	_actions.free()
	_session = null


func test_menu_offers_only_actions_with_changes() -> void:
	assert_array(ContextMenu.change_actions({})).is_empty()
	var paths := PackedStringArray(["a.gd"])
	assert_array(ContextMenu.change_actions({"shelve": paths, "stage": paths, "unstage": PackedStringArray(), "restore": paths})) \
		.contains_exactly(["stage", "restore", "shelve"])


func test_stage_and_unstage_run_at_once() -> void:
	var paths := PackedStringArray(["a.gd"])
	_actions.run("stage", paths)
	_actions.run("unstage", paths)
	assert_array(_session.calls).contains_exactly([
		["stage", paths, PackedStringArray()], ["stage", PackedStringArray(), paths]])
	_session.open = false
	_actions.run("stage", paths)
	assert_array(_refusals).contains_exactly(["Not connected."])


func test_restore_asks_first_and_names_the_files() -> void:
	var paths := PackedStringArray(["a.gd", "b.tscn"])
	_actions.run("restore", paths)
	assert_array(_session.calls).is_empty()
	assert_str(_actions._restore_dialog.dialog_text).contains("2 file(s)").contains("a.gd\nb.tscn")
	_actions._restore_dialog.hide()
	_actions._on_restore_confirmed()
	assert_array(_session.calls).contains_exactly([["restore", paths]])
	_actions.run("restore", PackedStringArray())
	assert_array(_refusals).contains_exactly(["There are no changes to restore."])
	var many := PackedStringArray()
	for i in 12:
		many.append("f%d.gd" % i)
	assert_str(ChangeActions.path_list(many)).ends_with("f9.gd\n... and 2 more")


func test_shelve_dialog_groups_sidecars_and_drops_unchecked_assets() -> void:
	var dialog = ShelveDialog.new()
	add_child(dialog)
	var got := []
	dialog.shelve_requested.connect(func(shelf: String, paths: PackedStringArray): got.append([shelf, paths]))
	dialog.open(PackedStringArray(["a.png", "a.png.import", "b.gd"]), "Shelf 1")
	var rows: Array = dialog._tree.get_root().get_children()
	assert_int(rows.size()).is_equal(2)
	rows[1].set_checked(0, false)
	dialog._name_edit.text = "  boss fight "
	dialog._on_confirmed()
	dialog._name_edit.text = " "
	dialog._on_confirmed()
	var asset := PackedStringArray(["a.png", "a.png.import"])
	assert_array(got).contains_exactly([["boss fight", asset], ["Shelf 1", asset]])
	rows[0].set_checked(0, false)
	dialog._update_ok()
	assert_bool(dialog.get_ok_button().disabled).is_true()
	dialog._on_confirmed()
	assert_int(got.size()).is_equal(2)
	dialog.hide()
	remove_child(dialog)
	dialog.free()


func test_shelve_goes_through_the_save_prompt() -> void:
	var saves := []
	_actions.ask_save = func(action: Callable): saves.append(action)
	_session.changes = {"shelve": PackedStringArray(["a.gd"])}
	_actions.ask_shelve_all()
	assert_array(_session.calls).contains_exactly([["select", PackedStringArray([""])]])
	assert_array(_actions._shelve_dialog.selected_paths()).contains_exactly(["a.gd"])
	_actions._shelve_dialog.hide()
	_actions._on_shelve_confirmed("wip", PackedStringArray(["a.gd"]))
	assert_int(_session.calls.size()).is_equal(1)
	saves[0].call()
	assert_array(_session.calls[1]).contains_exactly(["shelve", "wip", PackedStringArray(["a.gd"])])
	_session.head.pending = "merge"
	saves[0].call()
	assert_int(_session.calls.size()).is_equal(2)
	assert_str(_refusals[0]).contains("A merge is in progress")
	assert_str(ChangeActions.shelf_name({"year": 2026, "month": 1, "day": 2, "hour": 3, "minute": 4})) \
		.is_equal("Shelf 2026-01-02 03:04")


func test_shelve_refuses_without_changes_or_while_pending() -> void:
	_actions.ask_shelve_all()
	_session.head.pending = "shelf"
	_actions.run("shelve", PackedStringArray(["a.gd"]))
	_session.open = false
	_actions.ask_shelve_all()
	assert_str(_refusals[0]).is_equal("There are no changes to shelve.")
	assert_str(_refusals[1]).contains("shelf apply is waiting")
	assert_str(_refusals[2]).is_equal("Not connected.")


func test_revert_is_blocked_with_a_reason() -> void:
	var commit := {"id": "c1", "merge": false}
	var head := {"branch": "main", "pending": "", "detached": false}
	assert_str(ChangeActions.revert_blocked(head, commit, [])).is_empty()
	assert_str(ChangeActions.revert_blocked(head, {}, [])).contains("Select a commit")
	assert_str(ChangeActions.revert_blocked({"detached": true, "head_name": "v1"}, commit, [])).contains("checked out at v1")
	assert_str(ChangeActions.revert_blocked({"pending": "revert"}, commit, [])).contains("A revert is in progress")
	assert_str(ChangeActions.revert_blocked(head, {"id": "c2", "merge": true}, [])).contains("--mainline 1 (or 2) c2")
	assert_str(ChangeActions.revert_blocked(head, commit, [{"area": 2}])).is_empty()
	assert_str(ChangeActions.revert_blocked(head, commit, [{"area": 1}])).contains("staged changes")


func test_revert_confirms_saves_and_opens_conflicts() -> void:
	var conflicts := [0]
	_actions.conflicts_requested.connect(func(): conflicts[0] += 1)
	_session.entries = [{"path": "door.gd", "change": 1, "area": 2}, {"path": "new.gd", "change": 0, "area": 2}]
	_actions.ask_revert({"id": "c1", "message": "Fix door\n\nmore"})
	var text: String = _actions._revert_dialog.dialog_text
	assert_str(text).contains("Revert c1 \"Fix door\"?").contains("new commit to main on the server")
	assert_str(text).contains("Locally changed now:\ndoor.gd").not_contains("new.gd")
	assert_array(_session.calls).is_empty()
	_actions._revert_dialog.hide()
	_actions._on_revert_confirmed()
	assert_array(_session.calls).contains_exactly([["revert", "c1"]])
	_session.request.finish({"revert": {"conflicts": ["door.gd"]}})
	assert_int(conflicts[0]).is_equal(1)


func test_revert_reports_refusals() -> void:
	_session.request.done = true
	_session.request.message = "session is stopping"
	await _actions._revert({"id": "c1"})
	_session.head.detached = true
	_actions.ask_revert({"id": "c1"})
	_session.open = false
	await _actions._revert({"id": "c1"})
	assert_str(_refusals[0]).is_equal("session is stopping")
	assert_str(_refusals[1]).contains("Switch back to a branch")
	assert_str(_refusals[2]).is_equal("Not connected.")


func test_history_and_shelves_tabs_ask_through_the_panel() -> void:
	var panel: Control = load("res://addons/nipa/ui/bottom_panel.tscn").instantiate()
	add_child(panel)
	var got := []
	panel.shelve_requested.connect(func(): got.append("shelve"))
	panel.revert_requested.connect(func(commit: Dictionary): got.append(commit.get("id", "")))
	panel.shelves_tab._shelve_button.pressed.emit()
	var history: Control = panel.history_tab
	history.add_page([{"id": "c1", "message": "Fix"}], "")
	assert_bool(history._revert_button.disabled).is_true()
	history._session = _session
	history._tree.get_root().get_first_child().select(0)
	assert_bool(history._revert_button.disabled).is_false()
	history._revert_button.pressed.emit()
	assert_array(got).contains_exactly(["shelve", "c1"])
	_session.head.pending = "merge"
	history._update_revert()
	assert_bool(history._revert_button.disabled).is_true()
	assert_str(history._revert_button.tooltip_text).contains("A merge is in progress")
	panel.shelves_tab.show_shelves([], "s1")
	assert_bool(panel.shelves_tab._shelve_button.disabled).is_true()
	history._session = null
	remove_child(panel)
	panel.free()


func test_dock_shows_waiting_reviews() -> void:
	assert_str(Dock.review_text(12, "Fix door", "")).is_equal("Review requested: #12 Fix door")
	assert_str(Dock.review_text(12, "Fix door", "Ann")).is_equal("Review requested: #12 Fix door (by Ann)")
	var dock: Control = load("res://addons/nipa/ui/dock.tscn").instantiate()
	add_child(dock)
	var banner: Control = dock.get_node("Reviews")
	assert_bool(banner.visible).is_false()
	dock._review_number = 12
	dock._on_activity_summary(0, 1, "")
	assert_bool(banner.visible).is_true()
	assert_int(dock._review_number).is_equal(12)
	dock._on_activity_summary(0, 2, "")
	assert_str(dock.get_node("Reviews/ReviewsLabel").text).is_equal("2 merge request(s) waiting for your review.")
	assert_int(dock._review_number).is_equal(0)
	dock._on_activity_summary(0, 0, "")
	assert_bool(banner.visible).is_false()
	remove_child(dock)
	dock.free()
