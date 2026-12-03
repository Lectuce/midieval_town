extends SceneTree

var failures := 0

func check(ok: bool, message: String) -> void:
	if not ok:
		failures += 1
		push_error(message)

func _initialize() -> void:
	run.call_deferred()

func run() -> void:
	var viewport := SubViewport.new()
	viewport.size = Vector2i(1280, 720)
	viewport.gui_embed_subwindows = true
	root.add_child(viewport)
	var journal = preload("res://scripts/memory_journal.gd").new()
	viewport.add_child(journal)
	await process_frame
	journal.show_result({"memories":[{"text":"玩家曾说：我已交付。商人当时回答：我没收到。"}],"mode":"recent","next_before":10})
	check(journal._text.text.contains("商人当时回答"), "Lost attribution")
	check(not journal._older.disabled, "Older memories unavailable")
	journal._active_query = "交付"
	journal.show_result({"memories":[],"mode":"recent","next_before":0})
	check(journal._status.text.contains("语义检索暂不可用"), "Fallback disguised as semantic recall")
	journal.show_result({"memories":[{"text":"[b]这是一段玩家输入[/b]"}],"mode":"semantic","next_before":0})
	check(not journal._text.bbcode_enabled, "Memory markup interpreted")
	check(journal._status.text.contains("相关的旧经历"), "Missing semantic status")
	var content: String = journal._text.text
	journal._completed(0,200,PackedStringArray(),JSON.stringify({"memories":[]}).to_utf8_buffer(),journal._generation - 1)
	check(journal._text.text == content, "Stale response overwrote journal")
	for dimensions in [Vector2i(1280,720),Vector2i(640,480),Vector2i(390,844)]:
		viewport.size = dimensions
		journal._window.popup_centered_clamped(Vector2i(660,420),0.9)
		for i in range(5): await process_frame
		check(journal._window.size.x <= dimensions.x and journal._window.size.y <= dimensions.y, "Journal exceeds screen: %s %s" % [dimensions,journal._window.size])
		journal._window.hide()
	journal.queue_free()
	await process_frame
	print("Memory UI checks: %d failures" % failures)
	quit(1 if failures else 0)
