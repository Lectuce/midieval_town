extends SceneTree

func _initialize() -> void:
	run.call_deferred()

func run() -> void:
	ProjectSettings.set_setting("quest/base_url", "http://127.0.0.1:1")
	var game = load("res://game.tscn").instantiate()
	game.player_api_url = "http://127.0.0.1:1/api/player"
	root.add_child(game)
	await process_frame
	var dialogue = game.dialogue
	dialogue.open(game.get_node("Merchant"))
	dialogue._cancel_quest_request()
	dialogue.append_message("商人", "")
	dialogue.reply_index = dialogue.messages.size() - 1
	dialogue.reply_name = "商人"
	dialogue.request_id = "failed-turn"
	dialogue._set_waiting(true)
	dialogue._on_stream_event("failed-turn", "delta", {"text":"半句话"})
	dialogue._on_stream_event("failed-turn", "error", {"error":"请核对报价", "refresh_required":true})
	if dialogue.waiting or not dialogue.footer_label.text.contains("刷新状态") or not dialogue.messages[-1].contains("本轮未完成"):
		push_error("Model failure did not restore input and show reconciliation guidance")
		quit(1)
		return
	var failed_text: String = dialogue.messages[-1]
	dialogue._on_stream_event("failed-turn", "done", {"reply":"不能显示的成功回复"})
	if dialogue.messages[-1] != failed_text:
		push_error("Late success overwrote a failed turn")
		quit(1)
		return
	game.queue_free()
	await process_frame
	print("Model failure UI checks passed")
	quit(0)
