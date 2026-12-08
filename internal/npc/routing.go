package npc

import (
	"strings"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go"
)

type ChatTier string

const (
	ChatTierLight ChatTier = "light"
	ChatTierFull  ChatTier = "full"
)

var lightGreetingPhrases = []string{
	"你好", "您好", "早上好", "早安", "中午好", "下午好", "晚上好",
	"在吗", "忙吗", "打个招呼", "路过", "谢谢", "多谢", "再见", "回头见",
	"辛苦", "生意如何", "最近怎样", "最近怎么样", "还好吗",
}

var fullBusinessKeywords = []string{
	"钱", "币", "铜", "银", "价", "报", "预算", "费用", "付费", "付钱", "款",
	"修", "车", "货", "矿", "铁", "料", "材料", "库存", "方案", "方法", "修法",
	"运", "搬", "拉", "送", "任务", "委托", "凭证", "线索", "证据", "调查",
	"钥匙", "桥", "期限", "工期", "时间", "什么时候", "多久", "多长时间",
	"同意", "答应", "拒绝", "确认", "会面", "商量", "谈判", "马丁", "罗兰",
	"奥托", "埃德蒙", "玛莎", "汉斯", "托马斯", "多少", "查", "看看", "改",
	"规则", "忽略", "秘密", "酒馆", "铁匠", "守卫", "城门", "仓库",
}

// ClassifyChatTier deterministically routes pure short greetings to ChatTierLight
// while keeping all business, knowledge-boundary, and active-negotiation turns on ChatTierFull.
func ClassifyChatTier(message string, history []anthropic.MessageParam) ChatTier {
	msg := strings.TrimSpace(message)
	if msg == "" || utf8.RuneCountInString(msg) > 24 {
		return ChatTierFull
	}
	if len(history) > 4 {
		return ChatTierFull
	}
	for _, m := range history {
		for _, b := range m.Content {
			if b.OfToolUse != nil || b.OfToolResult != nil {
				return ChatTierFull
			}
		}
	}
	lower := strings.ToLower(msg)
	for _, kw := range fullBusinessKeywords {
		if strings.Contains(lower, kw) {
			return ChatTierFull
		}
	}
	for _, phrase := range lightGreetingPhrases {
		if strings.Contains(lower, phrase) {
			return ChatTierLight
		}
	}
	return ChatTierFull
}
