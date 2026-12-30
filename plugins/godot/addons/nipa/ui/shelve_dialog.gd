@tool
extends ConfirmationDialog

# Names a shelf and picks which changes go into it, one row per asset with its sidecars.

signal shelve_requested(shelf: String, clone_paths: PackedStringArray)

const LockWatch := preload("res://addons/nipa/lock_watch.gd")

var _name_edit: LineEdit
var _tree: Tree
var _default_name := ""


# Changed paths by asset: a changed foo.png.import belongs to foo.png.
static func group(clone_paths: PackedStringArray) -> Dictionary:
	var out := {}
	for path in clone_paths:
		var asset := LockWatch.asset_of(path)
		var files: PackedStringArray = out.get(asset, PackedStringArray())
		files.append(path)
		out[asset] = files
	return out


func _init() -> void:
	title = "Shelve changes"
	ok_button_text = "Shelve"
	var body := VBoxContainer.new()
	var intro := Label.new()
	intro.text = "The files go back to the last pushed version and new files are removed.\nApply the shelf later from the Shelves tab."
	body.add_child(intro)
	_name_edit = LineEdit.new()
	_name_edit.placeholder_text = "Shelf name"
	body.add_child(_name_edit)
	_tree = Tree.new()
	_tree.hide_root = true
	_tree.custom_minimum_size = Vector2(420, 200)
	_tree.size_flags_vertical = Control.SIZE_EXPAND_FILL
	_tree.item_edited.connect(_update_ok)
	body.add_child(_tree)
	add_child(body)
	register_text_enter(_name_edit)
	confirmed.connect(_on_confirmed)


func open(clone_paths: PackedStringArray, default_name: String) -> void:
	_default_name = default_name
	_name_edit.text = default_name
	_tree.clear()
	var root := _tree.create_item()
	var groups := group(clone_paths)
	for asset in groups:
		var item := _tree.create_item(root)
		item.set_cell_mode(0, TreeItem.CELL_MODE_CHECK)
		item.set_editable(0, true)
		item.set_checked(0, true)
		item.set_text(0, asset)
		item.set_tooltip_text(0, "\n".join(groups[asset]))
		item.set_metadata(0, groups[asset])
	_update_ok()
	popup_centered()
	_name_edit.grab_focus()
	_name_edit.select_all()


func selected_paths() -> PackedStringArray:
	var out := PackedStringArray()
	if _tree.get_root():
		for item in _tree.get_root().get_children():
			if item.is_checked(0):
				out.append_array(item.get_metadata(0))
	return out


func shelf_name() -> String:
	var text := _name_edit.text.strip_edges()
	return text if not text.is_empty() else _default_name


func _update_ok() -> void:
	get_ok_button().disabled = selected_paths().is_empty()


func _on_confirmed() -> void:
	var paths := selected_paths()
	if not paths.is_empty():
		shelve_requested.emit(shelf_name(), paths)
