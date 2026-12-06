package actor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

func GetKnownFacts(
	ctx context.Context,
	db *sql.DB,
	worldID string,
	npcID string,
) ([]KnownFact, error) {
	if worldID == "" || npcID == "" {
		return nil, fmt.Errorf("world id and NPC id are required")
	}

	// 确认这个角色确实存在于当前世界。
	if _, err := GetNPC(ctx, db, worldID, npcID); err != nil {
		return nil, fmt.Errorf("load NPC knowledge owner: %w", err)
	}

	// 只返回当前角色知道的内容。
	var facts []KnownFact
	switch npcID {
	case "merchant":
		facts = []KnownFact{
			{
				ID: "merchant_iron_order",
				Content: "马丁是这批失踪铁矿货车的收货人。" +
					"这条信息不包含货车的具体位置或失踪原因。",
				Source: "本人经营的生意。",
			},
		}

	case "blacksmith":
		facts = []KnownFact{
			{
				ID: "blacksmith_iron_need",
				Content: "罗兰的铁匠铺需要这批铁矿维持生产。" +
					"他没有亲眼见到这辆货车的行踪。",
				Source: "本人的生产需求；没有货车目击经历。",
			},
		}

	case "guard", "guard_2", "guard_3":
		facts = []KnownFact{
			{
				ID: "guards_cart_direction",
				Content: "你值守时亲眼看见一辆货车往城门西北方向驶去。" +
					"你没有检查车上的货物，" +
					"不能确认那就是马丁等待的铁矿货车。",
				Source: "本人值守时目击。",
			},
		}

	default:
		// 空列表表示尚未配置相关信息，不是请求失败。
		facts = []KnownFact{}
	}

	facts, err := appendTransportFacts(ctx, db, worldID, npcID, facts)
	if err != nil {
		return nil, err
	}
	return facts, nil
}

func appendTransportFacts(
	ctx context.Context,
	db *sql.DB,
	worldID string,
	npcID string,
	facts []KnownFact,
) ([]KnownFact, error) {
	if npcID != "porter" && npcID != "innkeeper" && npcID != "merchant" {
		return facts, nil
	}
	var hasTables bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='transport_followups')`).Scan(&hasTables); err != nil || !hasTables {
		return facts, err
	}
	if npcID == "porter" || npcID == "innkeeper" {
		var capKg, mins, fee int64
		err := db.QueryRowContext(ctx, `SELECT capacity_kg, minutes_per_batch, fee_per_batch FROM transport_capabilities WHERE world_id=? AND npc_id=?`, worldID, npcID).Scan(&capKg, &mins, &fee)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			facts = append(facts, KnownFact{
				ID:      "own_transport_capability",
				Content: fmt.Sprintf("你有分批运货的手推车，按每批%d千克、每趟%d分钟、每批%d枚钱币接运货物。", capKg, mins, fee),
				Source:  "本人的运输工具与公示条件。",
			})
		}
	}

	var phase, candidate, rejectedJSON, offerJSON, arriveAt string
	var delivered int64
	err := db.QueryRowContext(ctx, `SELECT phase, candidate, rejected_json, offer_json, arrive_at, delivered_kg FROM transport_followups WHERE world_id=? ORDER BY rowid DESC LIMIT 1`, worldID).Scan(&phase, &candidate, &rejectedJSON, &offerJSON, &arriveAt, &delivered)
	if errors.Is(err, sql.ErrNoRows) {
		return facts, nil
	}
	if err != nil {
		return nil, err
	}
	var rejected []string
	_ = json.Unmarshal([]byte(rejectedJSON), &rejected)
	var offer struct {
		NPC          string `json:"npc"`
		Name         string `json:"name"`
		Quantity     int64  `json:"quantity_kg"`
		Batches      int64  `json:"batches"`
		TotalFee     int64  `json:"total_fee"`
		TotalMinutes int64  `json:"total_minutes"`
	}
	_ = json.Unmarshal([]byte(offerJSON), &offer)

	if npcID == "merchant" {
		switch phase {
		case "payer":
			facts = append(facts, KnownFact{
				ID:      "merchant_transport_offer",
				Content: fmt.Sprintf("修车没谈妥，%s愿意分%d批运回现场%d千克铁矿，总运费%d枚、耗时%d分钟，正等你确认是否付这笔运费。", offer.Name, offer.Batches, offer.Quantity, offer.TotalFee, offer.TotalMinutes),
				Source:  "收到的分批运矿提议。",
			})
		case "running":
			facts = append(facts, KnownFact{
				ID:      "merchant_transport_running",
				Content: fmt.Sprintf("你已委托%s分批运回现场铁矿（总运费%d枚，已送达%d/%d千克，预计%s送毕），弃置货车仍未修复。", offer.Name, offer.TotalFee, delivered, offer.Quantity, arriveAt),
				Source:  "本人已确认的运矿委托。",
			})
		case "completed":
			facts = append(facts, KnownFact{
				ID:      "merchant_transport_completed",
				Content: fmt.Sprintf("%s已把%d千克铁矿分批运进你的仓库，弃置货车仍处于损坏状态。", offer.Name, offer.Quantity),
				Source:  "仓库入库记录。",
			})
		case "stopped":
			facts = append(facts, KnownFact{
				ID:      "merchant_transport_stopped",
				Content: "修车与分批运矿都没能成行，铁矿还在货车现场。",
				Source:  "本人经历的协商结果。",
			})
		}
		return facts, nil
	}

	if candidate == npcID {
		switch phase {
		case "carrier":
			facts = append(facts, KnownFact{
				ID:      "carrier_transport_offer",
				Content: fmt.Sprintf("马丁修车没谈妥，有人向你提出了分%d批运回现场%d千克铁矿的提议（总运费%d枚、耗时%d分钟），目前正等你决定接不接。", offer.Batches, offer.Quantity, offer.TotalFee, offer.TotalMinutes),
				Source:  "收到的分批运矿提议。",
			})
		case "payer":
			facts = append(facts, KnownFact{
				ID:      "carrier_transport_waiting_payer",
				Content: fmt.Sprintf("你已答应分%d批运回现场%d千克铁矿（总运费%d枚），正等马丁确认付款。", offer.Batches, offer.Quantity, offer.TotalFee),
				Source:  "本人的接单回应。",
			})
		case "running":
			facts = append(facts, KnownFact{
				ID:      "carrier_transport_running",
				Content: fmt.Sprintf("你已接下马丁的运矿委托，正在分批搬运（已送达%d/%d千克）。", delivered, offer.Quantity),
				Source:  "本人正在执行的运输。",
			})
		case "completed":
			facts = append(facts, KnownFact{
				ID:      "carrier_transport_completed",
				Content: fmt.Sprintf("你已完成马丁那批%d千克铁矿的搬运，货物已全部入库。", offer.Quantity),
				Source:  "本人完成的运输记录。",
			})
		}
		return facts, nil
	}

	for _, id := range rejected {
		if id == npcID {
			facts = append(facts, KnownFact{
				ID:      "carrier_transport_declined",
				Content: "此前有人问过你是否分批运回现场铁矿，你已经回绝过这单差事。",
				Source:  "本人的决定记录。",
			})
			break
		}
	}
	return facts, nil
}
