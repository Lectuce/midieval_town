extends CanvasLayer

var base_url := "http://127.0.0.1:18080"
var _window: AcceptDialog
var _query: LineEdit
var _status: Label
var _text: RichTextLabel
var _older: Button
var _request: HTTPRequest
var _generation := 0
var _before := 0
var _active_query := ""


func _ready() -> void:
	layer = 26
	var launcher := Button.new()
	launcher.text = "经历  [J]"
	add_child(launcher)
	launcher.set_anchors_and_offsets_preset(Control.PRESET_TOP_RIGHT)
	launcher.offset_left = -150
	launcher.offset_right = -20
	launcher.offset_top = 64
	launcher.offset_bottom = 104
	launcher.pressed.connect(toggle)
	_window = AcceptDialog.new()
	_window.title = "我的小镇经历"
	_window.min_size = Vector2i(280, 240)
	_window.get_ok_button().text = "合上记录"
	add_child(_window)
	var scroll := ScrollContainer.new()
	scroll.horizontal_scroll_mode = ScrollContainer.SCROLL_MODE_DISABLED
	_window.add_child(scroll)
	var column := VBoxContainer.new()
	column.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	column.size_flags_vertical = Control.SIZE_EXPAND_FILL
	column.add_theme_constant_override("separation", 10)
	scroll.add_child(column)
	_query = LineEdit.new()
	_query.placeholder_text = "回想一件事，例如：之前和罗兰说过的维修条件"
	_query.max_length = 256
	column.add_child(_query)
	_query.text_submitted.connect(func(_value: String): _load(false))
	var controls := HBoxContainer.new()
	column.add_child(controls)
	var search := Button.new()
	search.text = "回想 / 刷新"
	controls.add_child(search)
	search.pressed.connect(func(): _load(false))
	_older = Button.new()
	_older.text = "更早的经历"
	_older.disabled = true
	controls.add_child(_older)
	_older.pressed.connect(func(): _load(true))
	_status = Label.new()
	_status.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_status.add_theme_color_override("font_color", Color("edcf89"))
	column.add_child(_status)
	_text = RichTextLabel.new()
	_text.bbcode_enabled = false
	_text.selection_enabled = true
	_text.custom_minimum_size.y = 140
	_text.size_flags_vertical = Control.SIZE_EXPAND_FILL
	_text.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	_text.add_theme_font_size_override("normal_font_size", 17)
	column.add_child(_text)
	_window.visibility_changed.connect(func():
		if not _window.visible:
			_cancel()
	)


func is_open() -> bool:
	return is_instance_valid(_window) and _window.visible


func toggle() -> void:
	if is_open():
		_window.hide()
		return
	var world := get_parent()
	if world.has_method("is_ui_blocked") and world.is_ui_blocked():
		return
	_window.popup_centered_clamped(Vector2i(660, 420), 0.9)
	_load(false)


func _unhandled_key_input(event: InputEvent) -> void:
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_J:
		toggle()
		get_viewport().set_input_as_handled()


func _cancel() -> void:
	_generation += 1
	if is_instance_valid(_request):
		_request.cancel_request()
		_request.queue_free()
		_request = null


func _load(older: bool) -> void:
	_cancel()
	var query := _query.text.strip_edges()
	if older:
		query = _active_query
	else:
		_before = 0
		_active_query = query
	var url := base_url.trim_suffix("/") + "/api/player/memories"
	if not query.is_empty():
		url += "?q=" + query.uri_encode()
	elif _before > 0:
		url += "?before=" + str(_before)
	_status.text = "正在翻阅记录…"
	_older.disabled = true
	_request = HTTPRequest.new()
	_request.timeout = 8.0
	_request.body_size_limit = 262144
	add_child(_request)
	_request.request_completed.connect(_completed.bind(_generation))
	var err := _request.request(url, PackedStringArray(["Accept: application/json", "Cache-Control: no-cache"]))
	if err != OK:
		_status.text = "暂时无法读取经历，请重试。"
		_cancel()


func _completed(result: int, code: int, _headers: PackedStringArray, body: PackedByteArray, generation: int) -> void:
	if generation != _generation:
		return
	_cancel()
	if result != HTTPRequest.RESULT_SUCCESS or code != 200:
		_status.text = "暂时无法读取经历，旧记录保留。"
		return
	var data = JSON.parse_string(body.get_string_from_utf8())
	if not data is Dictionary or not data.get("memories") is Array:
		_status.text = "经历记录格式错误。"
		return
	show_result(data)


func show_result(data: Dictionary) -> void:
	var parts := PackedStringArray()
	for item in data.get("memories", []):
		if item is Dictionary:
			parts.append(str(item.get("text", "")))
	_text.text = "\n\n————————\n\n".join(parts) if not parts.is_empty() else "尚未记录经历。新的对话和调查会在后台自动保存。"
	_before = int(data.get("next_before", 0))
	_older.disabled = _before <= 0 or not _active_query.is_empty()
	if str(data.get("mode", "recent")) == "semantic":
		_status.text = "与你的问题相关的旧经历。过去的说法不代表现在的事实。"
	elif not _active_query.is_empty():
		_status.text = "语义检索暂不可用或暂无匹配，先展示近期经历。"
	else:
		_status.text = "历史对话与公开会面记录；当前物品、任务和协议以游戏状态为准。"
