extends SceneTree

const Presentation = preload("res://scripts/meeting_presentation.gd")
var failures := 0

func check(ok: bool, message: String) -> void:
	if not ok:
		failures += 1
		push_error(message)

func _initialize() -> void:
	run.call_deferred()

func run() -> void:
	var directory := OS.get_environment("CYBERTOWN_ACCEPTANCE_DIR")
	if directory.is_empty():
		push_error("Run scripts/Test-MeetingUI.ps1 to generate domain snapshots first.")
		quit(1)
		return
	var snapshots: Array = []
	for filename in ["negotiation.json", "execution.json"]:
		var data = JSON.parse_string(FileAccess.get_file_as_string(directory.path_join(filename)))
		if not data is Array:
			push_error("Missing domain snapshots: " + filename)
			quit(1)
			return
		snapshots.append_array(data)
	var viewport := SubViewport.new()
	viewport.size = Vector2i(1280, 720)
	viewport.gui_embed_subwindows = true
	viewport.render_target_update_mode = SubViewport.UPDATE_ALWAYS
	root.add_child(viewport)
	ProjectSettings.set_setting("quest/base_url", "http://127.0.0.1:1")
	var game = load("res://game.tscn").instantiate()
	game.player_api_url = "http://127.0.0.1:1/api/player"
	viewport.add_child(game)
	await process_frame
	var dialogue = game.dialogue
	dialogue.open(game.get_node("Merchant"))
	dialogue._cancel_quest_request()
	dialogue._select_page(2)
	var panel = dialogue.repair_ui
	panel._cancel_request()
	var controls = panel._meeting_controls
	controls._timer.stop()
	controls._cancel_http()
	var view = controls._meeting_view
	var completed: Dictionary = {}
	for sample in snapshots:
		# Each file is an independent temporary world; reset its local session cache.
		if sample.label in ["discussing", "pending", "blocked", "followup", "followup_travelling"]:
			controls._session.clear()
			controls._last_proposal_stamp = ""
			panel.show_cards([])
		var session: Dictionary = sample.negotiation
		controls._accept_session(session)
		view._show_session(session)
		check(not controls._status.text.contains("town-director"), "Internal actor ID was displayed")
		check(not controls._status.text.contains("导演") and not view._status.text.contains("导演") and not view._text.text.contains("导演"), "Director meta-label leaked into UI")
		check(not view._text.text.contains("远程接洽"), "Internal relay label leaked into UI")
		check(not controls._status.text.contains("镇上消息") and not view._status.text.contains("镇上消息") and not view._text.text.contains("镇上消息"), "Town narrator leaked into UI")
		check(panel._details.text.contains(Presentation.method_name(session.proposal)), "Missing method name")
		if sample.label == "followup_travelling":
			check(view._status.text.contains("马丁正前往") and view._status.text.contains("奥托"), "Missing followup travelling status")
		if sample.label == "followup":
			check(view._status.text.contains("往返") and view._status.text.contains("奥托"), "Missing followup shuttle status")
			check(view._text.text.contains("运矿进展") and view._text.text.contains("奥托") and not view._text.text.contains("porter"), "Followup transcript did not localize carrier")
		if sample.label == "answer":
			check(view._text.text.contains("回应：你最晚什么时候需要用车"), "Answer lost its question")
		if sample.label == "counteroffer":
			check(panel._details.text.contains("整修旧件") and panel._details.text.contains("120"), "New quote not selected")
		if sample.label in ["pending", "repairing", "completed", "blocked"]:
			var expected := str({"pending":"等待开工核验", "repairing":"正在维修", "completed":"维修完成", "blocked":"执行受阻"}[sample.label])
			check(panel._details.text.contains(expected) and view._status.text.contains(expected) and controls._status.text.contains(expected), "Outcome differs across panels: " + sample.label)
			check(not controls._input.editable and controls._cancel_button.disabled, "Agreement still allows speaking/cancellation")
		if sample.label == "repairing":
			check(view._status.text.contains("游戏时间"), "Finish time looks like wall clock")
		if sample.label == "completed":
			completed = session.duplicate(true)
		if sample.label == "blocked":
			check(not view._status.text.contains("未达成协议"), "Execution failure erased agreement")
		# Unchanged snapshots must not append duplicate utterances.
		var previous: String = view._text.text
		view._show_session(session)
		check(previous == view._text.text, "Duplicate transcript on refresh")
	# Reopen after leaving: recover the latest record and ignore cancelled callbacks.
	panel.close_panel()
	var old_generation: int = controls._generation
	panel.open_for("merchant", "http://127.0.0.1:1")
	panel._cancel_request()
	check(not controls._loaded, "Reopen did not invalidate latest-session cache")
	controls._session.clear()
	controls._accept_session(completed)
	var stale: Dictionary = completed.duplicate(true)
	stale.revision = int(completed.revision) - 1
	stale.execution.status = "pending"
	controls._accept_session(stale)
	check(controls._status.text.contains("维修完成"), "Old revision overwrote completion")
	controls._on_response(0,200,PackedStringArray(),JSON.stringify({"negotiation":stale}).to_utf8_buffer(),old_generation)
	check(controls._status.text.contains("维修完成"), "Cancelled callback overwrote reopened session")
	# Quote-list responses omit execution, but must not remove a known outcome.
	panel.show_cards([completed.proposal])
	check(panel._details.text.contains("维修完成"), "Quote refresh erased execution result")
	var unknown: Dictionary = completed.proposal.duplicate(true)
	unknown.erase("execution")
	check(not Presentation.proposal_text(unknown).contains("正在维修"), "Executed quote was treated as a running job")
	for dimensions in [Vector2i(1280,720),Vector2i(640,480),Vector2i(390,844)]:
		viewport.size = dimensions
		dialogue._layout_panel()
		for i in range(5): await process_frame
		var rect: Rect2 = dialogue.panel.get_global_rect()
		check(rect.size.y <= dimensions.y * 0.60 and rect.position.x >= 0 and rect.end.x <= dimensions.x + 1 and rect.end.y <= dimensions.y + 1, "Panel exceeded bounds: %s %s" % [dimensions,rect])
		var capture := OS.get_environment("CYBERTOWN_UI_CAPTURE")
		if not capture.is_empty():
			await RenderingServer.frame_post_draw
			viewport.get_texture().get_image().save_png(capture.path_join("meeting-%dx%d.png" % [dimensions.x,dimensions.y]))
		view._show_session(completed)
		view.popup_centered_clamped(Vector2i(720,440),0.9)
		for i in range(5): await process_frame
		check(view.size.x <= dimensions.x and view.size.y <= dimensions.y, "Meeting window exceeds viewport: %s %s" % [dimensions,view.size])
		if not capture.is_empty():
			await RenderingServer.frame_post_draw
			viewport.get_texture().get_image().save_png(capture.path_join("transcript-%dx%d.png" % [dimensions.x,dimensions.y]))
		view.close_view()
	game.queue_free()
	await process_frame
	print("Meeting UI checks: %d failures" % failures)
	quit(1 if failures else 0)
