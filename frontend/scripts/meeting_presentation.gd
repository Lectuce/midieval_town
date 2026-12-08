extends RefCounted

# Only present public snapshots; never infer execution from an agreement.
static func actor_name(actor: String) -> String:
	return str({"merchant": "马丁", "blacksmith": "罗兰", "player-1": "你",
		"porter": "奥托", "innkeeper": "玛莎"}.get(actor, "参与者"))


static func method_name(card: Dictionary) -> String:
	return str({"replace_parts": "更换损坏部件", "reuse_parts": "整修旧件"}.get(
		str(card.get("method_id", "")), "旧报价，修法需重新确认"))


static func game_time(value: String) -> String:
	# These are world dates, not the browser's real-world clock or timezone.
	return value.replace("T", " ").trim_suffix("Z").left(16)


static func execution_text(execution: Dictionary) -> String:
	var state := str(execution.get("status", ""))
	var heading := str({
		"pending": "双方已同意 · 等待开工核验",
		"repairing": "正在维修 · 已付款并消耗材料",
		"completed": "维修完成",
		"blocked": "协议已成立 · 执行受阻"
	}.get(state, "维修状态待查询"))
	var detail := str(execution.get("message", ""))
	if state == "blocked" and not detail.is_empty():
		heading += "\n" + detail
	var finish := str(execution.get("finish_at", ""))
	if state == "repairing" and not finish.is_empty():
		heading += "\n预计完成：%s（游戏时间）" % game_time(finish)
	elif state == "completed" and not finish.is_empty():
		heading += "\n完成于：%s（游戏时间）" % game_time(finish)
	return heading


static func proposal_text(card: Dictionary) -> String:
	if card.is_empty():
		return "暂无维修报价。"
	var state := str(card.get("status", ""))
	var status_text := "等待罗兰确认"
	if state == "cancelled":
		status_text = "这份报价已取消，请查看最新报价"
	elif state == "confirmed":
		status_text = "双方已确认 · 开工状态待查询"
	elif state == "executed":
		status_text = "已执行 · 维修进度待查询"
	elif bool(card.get("delivered", false)):
		status_text = "马丁已收到 · 尚未同意"
	elif bool(card.get("worker_confirmed", false)):
		status_text = "罗兰已确认 · 尚未转交"
	var execution = card.get("execution")
	if execution is Dictionary and str(execution.get("proposal_id", "")) == str(card.get("id", "")):
		status_text = execution_text(execution)
	return ("%s｜马丁付款，罗兰供料\n工钱 %d 枚钱币 · 材料 %d 份 · 工时 %d 分钟\n%s" % [
		method_name(card), int(card.get("price_coins", 0)), int(card.get("material_count", 0)),
		int(card.get("duration_minutes", 0)), status_text])


static func session_text(session: Dictionary) -> String:
	if session.is_empty():
		return "报价条件有分歧或需核对工期预算时，可邀请马丁和罗兰当面商量。"
	var followup = session.get("followup")
	if followup is Dictionary:
		var phase := str(followup.get("phase", ""))
		var offer = followup.get("offer")
		var carrier := actor_name(str(followup.get("candidate", "")))
		var total_fee := 0
		var total_minutes := 0
		var quantity := 0
		var batches := 0
		if offer is Dictionary:
			if not str(offer.get("name", "")).is_empty():
				carrier = str(offer.get("name", ""))
			total_fee = int(offer.get("total_fee", 0))
			total_minutes = int(offer.get("total_minutes", 0))
			quantity = int(offer.get("quantity_kg", 0))
			batches = int(offer.get("batches", 0))
		var delivered := int(followup.get("delivered_kg", 0))
		return "货车未修成 · 分批运矿\n" + str({
			"director": "正在统筹可用运矿人手",
			"travelling": "马丁正前往%s处商量运矿" % carrier,
			"carrier": "马丁已到%s处，正询问分批运矿（%d批共%d千克，运费%d枚，%d分钟）" % [carrier, batches, quantity, total_fee, total_minutes],
			"payer": "%s愿意接运，正等待马丁确认%d枚运费" % [carrier, total_fee],
			"running": "%s正在往返货车现场与仓库运矿（已入库 %d/%d 千克，预计送达：%s）" % [carrier, delivered, quantity, game_time(str(followup.get("arrive_at", "")))],
			"completed": "%s已将铁矿全部运入马丁仓库（弃置货车仍待修）" % carrier,
			"stopped": "本次修车与分批运矿均未成行"
		}.get(phase, "正在查询"))
	var state := str(session.get("status", ""))
	var execution = session.get("execution")
	if state == "agreed" and execution is Dictionary:
		return execution_text(execution)
	var text := str({"inviting": "正在等待双方回应", "travelling": "双方正在赶往会面地点",
		"discussing": "双方正在商量", "agreed": "双方已同意 · 开工状态待查询",
		"blocked": "本次商量未达成协议", "cancelled": "会面已取消", "failed": "本次协商中断"}.get(state, "正在查询会面"))
	if state == "discussing":
		var actor := str(session.get("next_actor_id", ""))
		text += "\n" + ("等待%s回应" % actor_name(actor) if actor in ["merchant", "blacksmith"] else "正在安排下一次交谈")
	elif state in ["blocked", "failed", "cancelled"]:
		var reason := str(session.get("end_reason", ""))
		if not reason.is_empty():
			text += "\n" + reason
	return text


static func transcript(messages: Array) -> String:
	var by_id := {}
	for value in messages:
		if value is Dictionary and not str(value.get("event_id", "")).is_empty():
			by_id[str(value["event_id"])] = str(value.get("speech", ""))
	var seen := {}
	var lines := PackedStringArray()
	for value in messages:
		if not value is Dictionary:
			continue
		var id := str(value.get("event_id", ""))
		var speech := str(value.get("speech", "")).strip_edges()
		if speech.is_empty() or (not id.is_empty() and seen.has(id)):
			continue
		seen[id] = true
		var reply := str(value.get("reply_to_event_id", ""))
		var line := actor_name(str(value.get("actor", "")))
		if by_id.has(reply):
			var question := str(by_id[reply]).replace("\n", " ")
			line += "（回应：%s）" % (question.left(40) + "…" if question.length() > 40 else question)
		lines.append(line + "：\n" + speech)
	return "\n\n".join(lines)


static func followup_transcript(followup: Dictionary) -> String:
	var lines := PackedStringArray()
	var offer = followup.get("offer")
	if offer is Dictionary and not str(offer.get("npc", "")).is_empty():
		var carrier := str(offer.get("name", actor_name(str(offer.get("npc", "")))))
		lines.append("当前运矿提议：%s · 分%d批共%d千克 · 总运费%d枚 · 总耗时%d分钟" % [
			carrier, int(offer.get("batches", 0)), int(offer.get("quantity_kg", 0)),
			int(offer.get("total_fee", 0)), int(offer.get("total_minutes", 0))])
	for message in followup.get("messages", []):
		if message is Dictionary:
			var actor := str(message.get("actor", ""))
			if not actor in ["merchant", "blacksmith", "porter", "innkeeper", "player-1"]:
				continue
			var text := str(message.get("text", "")).strip_edges()
			if text.is_empty():
				continue
			lines.append(actor_name(actor) + "：\n" + text)
	return "\n\n".join(lines)


static func update_transcript(label: RichTextLabel, content: String) -> void:
	if label.text == content:
		return
	var scroll := label.get_v_scroll_bar()
	var old_position := scroll.value
	var follow := label.text.is_empty() or scroll.value >= scroll.max_value - scroll.page - 8
	label.scroll_following = follow
	label.text = content
	if not follow:
		scroll.set_deferred("value", old_position)
