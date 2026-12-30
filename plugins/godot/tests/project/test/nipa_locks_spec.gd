extends GdUnitTestSuite

const ContextMenu := preload("res://addons/nipa/context_menu.gd")
const LockBadge := preload("res://addons/nipa/ui/lock_badge.gd")
const NipaPlugin := preload("res://addons/nipa/nipa_plugin.gd")


class FakeSession:
	extends RefCounted
	signal locks_changed(paths: PackedStringArray)
	var locks: Array = []
	var info := {}
	var renewed := []

	func is_open() -> bool:
		return true

	func get_locks() -> Array:
		return locks

	func get_lock_info(_clone_path: String) -> Dictionary:
		return info

	func request_lock_renew(paths: PackedStringArray) -> void:
		renewed.append(paths)


func test_context_menu_offers_lock_for_free_files() -> void:
	assert_array(ContextMenu.entries_for([{"state": "free"}, {"state": "free"}])).contains_exactly([ContextMenu.LOCK])


func test_context_menu_offers_unlock_for_my_files() -> void:
	assert_array(ContextMenu.entries_for([{"state": "mine"}])).contains_exactly([ContextMenu.UNLOCK])


func test_context_menu_names_the_holders_of_locked_files() -> void:
	var entries := ContextMenu.entries_for([
		{"state": "theirs", "holder": "Ann"},
		{"state": "theirs", "holder": "Ann"},
		{"state": "theirs", "holder": "Bob"},
	])
	assert_array(entries).contains_exactly(["Nipa: Locked by Ann", "Nipa: Locked by Bob"])


func test_context_menu_mixed_selection() -> void:
	var entries := ContextMenu.entries_for([{"state": "mine"}, {"state": "free"}, {"state": "theirs", "holder": "Ann"}])
	assert_array(entries).contains_exactly([ContextMenu.UNLOCK, ContextMenu.LOCK, "Nipa: Locked by Ann"])
	assert_array(ContextMenu.entries_for([])).is_empty()


func test_badge_text_per_lock_state() -> void:
	assert_str(LockBadge.describe({"state": "mine"})).is_equal("Locked by you")
	assert_str(LockBadge.describe({"state": "theirs", "holder": "Ann"})).is_equal("Locked by Ann")
	assert_str(LockBadge.describe({"state": "mine", "expiry": "expires in 3h"})).is_equal("Locked by you, expires in 3h")
	assert_str(LockBadge.describe({"state": "theirs", "holder": "Ann", "expiry": "expired"})).is_equal("Locked by Ann, expired")
	assert_str(LockBadge.describe({})).is_equal("Not locked")
	assert_str(LockBadge.action_for({"state": "mine"})).is_equal("Unlock")
	assert_str(LockBadge.action_for({"state": "free"})).is_equal("Lock")
	assert_str(LockBadge.action_for({"state": "theirs"})).is_equal(LockBadge.ASK)


func test_edit_action_locks_free_files_warns_on_theirs() -> void:
	assert_str(NipaPlugin.edit_action({"state": "free", "relevant": true}, true)).is_equal("lock")
	assert_str(NipaPlugin.edit_action({"state": "free", "relevant": true}, false)).is_empty()
	assert_str(NipaPlugin.edit_action({"state": "theirs", "relevant": true}, false)).is_equal("warn")
	assert_str(NipaPlugin.edit_action({"state": "mine", "relevant": true}, true)).is_empty()
	assert_str(NipaPlugin.edit_action({"state": "theirs", "relevant": false}, true)).is_empty()
	assert_str(NipaPlugin.edit_action({"state": "mine", "relevant": true, "expired": true}, true)).is_equal("lock")
	assert_str(NipaPlugin.edit_action({"state": "mine", "relevant": true, "expired": true}, false)).is_empty()


func test_next_expiry_wait_picks_the_soonest_lock() -> void:
	assert_float(NipaPlugin.next_expiry_wait([], 100.0)).is_equal(-1.0)
	assert_float(NipaPlugin.next_expiry_wait([{"expires_at": 0}, {}], 100.0)).is_equal(-1.0)
	assert_float(NipaPlugin.next_expiry_wait([{"expires_at": 400}, {"expires_at": 130}], 100.0)).is_equal(31.0)
	assert_float(NipaPlugin.next_expiry_wait([{"expires_at": 90}], 100.0)).is_equal(NipaPlugin.EXPIRED_RETRY_SEC)


func test_badge_renews_an_expiring_lock_and_ticks_only_then() -> void:
	var badge: Control = load("res://addons/nipa/ui/lock_badge.tscn").instantiate()
	add_child(badge)
	var fake := FakeSession.new()
	badge._session = fake
	badge.clone_path = "art/a.png"
	fake.info = {"state": "mine", "expires_at": 4102444800, "expiry": "expires in 3h", "renewable": true}
	badge.refresh()
	assert_str(badge.get_node("StateLabel").text).is_equal("Locked by you, expires in 3h")
	assert_bool(badge.get_node("RenewButton").visible).is_true()
	assert_bool(badge._expiry_timer.is_stopped()).is_false()
	badge._on_renew_pressed()
	assert_array(fake.renewed[0]).contains_exactly(["art/a.png"])
	fake.info = {"state": "mine", "expires_at": 0}
	badge.refresh()
	assert_bool(badge.get_node("RenewButton").visible).is_false()
	assert_bool(badge._expiry_timer.is_stopped()).is_true()
	badge._session = null
	remove_child(badge)
	badge.free()


func test_lock_settings_defaults() -> void:
	assert_bool(NipaSettings.auto_lock()).is_true()
	assert_bool(NipaSettings.strict_read_only()).is_false()
	assert_array(NipaSettings.lock_extensions()).contains(["tscn", "png"])


func test_lock_expiry_setting_is_off_by_default_and_clamped() -> void:
	assert_int(NipaSettings.lock_expiry_hours()).is_equal(0)
	ProjectSettings.set_setting(NipaSettings.EXPIRY_SETTING, -3)
	assert_int(NipaSettings.lock_expiry_hours()).is_equal(0)
	ProjectSettings.set_setting(NipaSettings.EXPIRY_SETTING, 1000)
	assert_int(NipaSettings.lock_expiry_hours()).is_equal(168)
	ProjectSettings.set_setting(NipaSettings.EXPIRY_SETTING, null)


func test_dock_reacts_to_locks_changed() -> void:
	var dock: Control = load("res://addons/nipa/ui/dock.tscn").instantiate()
	add_child(dock)
	var label: Label = dock.get_node("LocksLabel")
	assert_str(label.text).is_equal("Locks: 0 yours, 0 by others")

	var fake := FakeSession.new()
	dock._session = fake
	fake.locks_changed.connect(dock._on_locks_changed)
	fake.locks = [{"mine": true}, {"mine": false}, {"mine": false}]
	fake.locks_changed.emit(PackedStringArray())
	assert_str(label.text).is_equal("Locks: 1 yours, 2 by others")

	fake.locks_changed.disconnect(dock._on_locks_changed)
	dock._session = null
	remove_child(dock)
	dock.free()


func test_dock_lock_commit_dialog_lists_the_files() -> void:
	var dock: Control = load("res://addons/nipa/ui/dock.tscn").instantiate()
	add_child(dock)
	dock._on_commit_locks_needed("msg", PackedStringArray(["art/a.png", "art/b.png"]))
	var dialog: ConfirmationDialog = dock.get_node("LockCommitDialog")
	assert_bool(dialog.visible).is_true()
	assert_str(dialog.ok_button_text).is_equal("Lock 2 file(s) and commit")
	assert_str(dialog.dialog_text).contains("art/b.png")
	dialog.hide()
	remove_child(dock)
	dock.free()


func test_bottom_panel_lists_locks() -> void:
	var panel: Control = load("res://addons/nipa/ui/bottom_panel.tscn").instantiate()
	add_child(panel)
	assert_str(panel.get_node("Locks/Toolbar/Summary").text).is_equal("0 lock(s), 0 yours")
	assert_bool(panel.get_node("Locks/Toolbar/ReleaseButton").disabled).is_true()
	remove_child(panel)
	panel.free()


func test_bottom_panel_shows_expiry_and_renews() -> void:
	var panel: Control = load("res://addons/nipa/ui/bottom_panel.tscn").instantiate()
	add_child(panel)
	var fake := FakeSession.new()
	panel._session = fake
	fake.locks = [
		{"id": "1", "path": "art/a.png", "mine": true, "expires_at": 4102444800, "expiry": "expires in 2m", "renewable": true},
		{"id": "2", "path": "art/b.png", "mine": true, "expires_at": 0, "expiry": ""},
	]
	panel.refresh()
	assert_bool(panel._expiry_timer.is_stopped()).is_false()
	assert_int(panel.shelves_tab.get_index()).is_equal(panel.get_tab_count() - 1)
	var items: Array = panel._tree.get_root().get_children()
	assert_str(items[0].get_text(3)).is_equal("expires in 2m")
	assert_str(items[1].get_text(3)).is_empty()
	items[1].select(0)
	assert_bool(panel._renew_button.disabled).is_true()
	items[0].select(0)
	assert_bool(panel._renew_button.disabled).is_false()
	panel._on_renew_pressed()
	assert_array(fake.renewed[0]).contains_exactly(["art/a.png"])

	fake.locks[0]["expiry"] = "expires in 1m"
	panel._update_expiry()
	assert_str(items[0].get_text(3)).is_equal("expires in 1m")
	fake.locks[0]["expiry"] = "expires in 1h"
	panel.refresh()
	assert_str(panel._selected_lock().get("path", "")).is_equal("art/a.png")
	fake.locks = []
	panel.refresh()
	assert_bool(panel._expiry_timer.is_stopped()).is_true()
	assert_bool(panel._renew_button.disabled).is_true()
	panel._session = null
	remove_child(panel)
	panel.free()


func test_bottom_panel_expiry_tooltip_is_local_time() -> void:
	var panel_script := load("res://addons/nipa/ui/bottom_panel.gd")
	assert_str(panel_script.expiry_tooltip(0, 0)).is_empty()
	assert_str(panel_script.expiry_tooltip(1767323045, 0)).is_equal("Expires 2026-01-02 03:04")
	assert_str(panel_script.expiry_tooltip(1767323045, 420)).is_equal("Expires 2026-01-02 10:04")


func test_bottom_panel_scope_label() -> void:
	var panel_script := load("res://addons/nipa/ui/bottom_panel.gd")
	assert_str(panel_script.scope_label({"global": true, "project_wide": true})).is_equal("project-wide")
	assert_str(panel_script.scope_label({"global": true})).is_equal("mainline")
	assert_str(panel_script.scope_label({"global": false, "branch": "feature"})).is_equal("feature")
