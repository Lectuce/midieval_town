package memory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
)

type liveTargetTopic struct {
	slug     string
	question string
	answer   string
	queries  [5]string
}

var liveTargetTopics = []liveTargetTopic{
	{
		slug:     "coke_stock",
		question: "后院煤仓的焦炭还能撑几天锻造？",
		answer:   "铁匠铺后院煤仓里还有十二筐焦炭，够连续锻造三天。",
		queries: [5]string{
			"煤仓里的焦炭还够用几天？",
			"铁匠铺目前还剩多少筐焦炭？",
			"后院存的燃料能支撑几天打铁？",
			"十二筐焦炭够连续锻造多久？",
			"锻造用煤库存还能撑多长时间？",
		},
	},
	{
		slug:     "axle_damage_cause",
		question: "货车左前轴到底是怎么断的？",
		answer:   "断掉的左前车轴是被暗沟里的尖石磕裂的，不是超载压坏。",
		queries: [5]string{
			"左前车轴为什么会断裂？",
			"车轴是被超载压断的还是撞坏的？",
			"暗沟里的石头对车轴造成了什么损坏？",
			"货车前轴损坏的真正原因是什么？",
			"左前轴裂开是不是超重导致的？",
		},
	},
	{
		slug:     "new_axle_spec",
		question: "重打一根新橡木车轴怎么收费、怎么做？",
		answer:   "新打一根橡木包铁车轴需要三两银子，且要刷两遍桐油防潮。",
		queries: [5]string{
			"新打造橡木包铁车轴要多少钱？",
			"做一根新车轴需要刷几遍桐油？",
			"包铁橡木车轴怎么防潮以及报价多少？",
			"重打一根车轴得花几两银子？",
			"新车轴防潮处理和费用怎么算？",
		},
	},
	{
		slug:     "west_gate_sighting",
		question: "西门哨所最后在哪看到失踪的货车？",
		answer:   "西门哨所记录：那辆失踪货车最后一次出现是在大雾前经过磨坊岔路。",
		queries: [5]string{
			"失踪货车最后出现在什么地方？",
			"西门哨所登记的货车目击位置在哪？",
			"大雾之前货车经过了哪条岔路？",
			"磨坊岔路是不是货车最后的目击点？",
			"哨所记录里货车消失前去了哪？",
		},
	},
	{
		slug:     "wheel_rim_size",
		question: "这辆货车的轮辋标准尺寸是多少？",
		answer:   "车轮标准轮辋直径是四尺二寸，备用窄轮装上去会卡住刹车闸。",
		queries: [5]string{
			"货车车轮的标准轮辋直径是多少？",
			"为什么不能直接装备用窄轮？",
			"四尺二寸的轮辋配哪种车轮？",
			"换上窄轮会不会卡死刹车闸？",
			"标准车轮直径多大、备用轮有啥问题？",
		},
	},
	{
		slug:     "blackstone_bridge_limit",
		question: "前面那座黑石桥能承受多重的货车？",
		answer:   "黑石桥的木板年久失修，单车总重超过八百斤就会发出异响。",
		queries: [5]string{
			"黑石桥最多能过多少斤的车？",
			"为什么车过黑石桥超过八百斤会响？",
			"木板老化的黑石桥承重上限是多少？",
			"单车总重九百斤能稳妥过黑石桥吗？",
			"黑石桥木板异响的重量临界点是多少？",
		},
	},
	{
		slug:     "double_freight_bonus",
		question: "马丁有没有说过赶在日落前装船会加钱？",
		answer:   "马丁私下托人带话：如果能赶在日落前装船，运费可以按双倍结算。",
		queries: [5]string{
			"日落前赶到装船运费怎么算？",
			"马丁托人带的加急运费条件是什么？",
			"什么时候送达能拿到双倍运费？",
			"太阳落山前装船马丁给多少运费？",
			"提前完成装船的翻倍报酬约定是谁提的？",
		},
	},
	{
		slug:     "warehouse_spare_key",
		question: "仓库铜锁的备用钥匙放在哪了？",
		answer:   "仓库铜锁的备用钥匙挂在旅店柜台后面第三排铜钩上。",
		queries: [5]string{
			"仓库铜锁备用钥匙挂在哪里？",
			"旅店柜台后面的铜钩上挂着什么钥匙？",
			"第几排铜钩能找到仓库备用钥匙？",
			"去哪拿开仓库铜锁的备用钥匙？",
			"旅店柜台后方第几排钩子放着钥匙？",
		},
	},
	{
		slug:     "mule_horseshoes",
		question: "老周说那两匹拉矿的骡子有什么毛病？",
		answer:   "老车夫老周说拉矿石的那两匹栗色骡子最近蹄铁松了，得先钉掌。",
		queries: [5]string{
			"拉矿石的栗色骡子出发前要修什么？",
			"老车夫老周提醒骡子哪儿出问题了？",
			"为什么两匹骡子得先钉掌再拉货？",
			"蹄铁松动的是哪两匹牲口？",
			"老周交代栗色骡子需要先处理什么？",
		},
	},
	{
		slug:     "waxed_canvas_rain",
		question: "下雨走山路运铁矿要怎么防潮？",
		answer:   "雨季山路泥泞，铁矿袋必须蒙上双层浸蜡油布，否则容易受潮结块。",
		queries: [5]string{
			"雨季运铁矿用什么遮盖才不会结块？",
			"为什么要给矿袋盖双层浸蜡油布？",
			"铁矿袋受潮结块怎么预防？",
			"山路下雨时矿石用几层油布蒙住？",
			"浸蜡油布在雨天运矿起什么作用？",
		},
	},
	{
		slug:     "bellows_cadence",
		question: "打新件时风箱每分钟鼓风多少下最合适？",
		answer:   "熔炉最佳风箱鼓风频率是每分钟三十下，再快会把铁坯烧过火。",
		queries: [5]string{
			"熔炉风箱一分钟拉多少下最好？",
			"鼓风太快超过三十下会怎样？",
			"每分钟三十下的鼓风频率用来干嘛？",
			"怎么避免把铁坯烧过火？",
			"控制熔炉火候的风箱节奏是多少？",
		},
	},
	{
		slug:     "north_ridge_torches",
		question: "护卫队长对夜走北岭林道有什么要求？",
		answer:   "护卫队长卡伦要求押运铁矿经过北岭林道时至少配备两支火把。",
		queries: [5]string{
			"经过北岭林道至少要带几支火把？",
			"卡伦队长规定押运经过林道带什么照明？",
			"北岭林道押运铁矿的安全配备要求是什么？",
			"为什么必须准备两支以上火把过北岭？",
			"护卫队长对北岭林道夜间行车有什么指示？",
		},
	},
	{
		slug:     "pier_shed_expiry",
		question: "码头七号货棚的租期什么时候到期、续租多少钱？",
		answer:   "商会在码头租的七号货棚今晚子时到期，延租一天要补四枚铜币。",
		queries: [5]string{
			"码头七号货棚什么时候到期？",
			"七号货棚延租一天要补几枚铜币？",
			"今晚子时到期的货棚续租费用是多少？",
			"商会在码头租了几号货棚、怎么续费？",
			"补四枚铜币能延长货棚多少天租期？",
		},
	},
	{
		slug:     "misplaced_rivets",
		question: "学徒阿林把那十斤铆钉错放到哪去了？",
		answer:   "罗兰学徒阿林上周把十斤铆钉错放进了东墙角标着废铁的木桶。",
		queries: [5]string{
			"十斤铆钉被阿林误放到什么容器里了？",
			"东墙角标着废铁的木桶里有什么好料？",
			"罗兰学徒上周把铆钉放错了哪儿？",
			"到哪里找丢失的那十斤铆钉？",
			"东墙角废铁桶里的十斤零件是谁放的？",
		},
	},
	{
		slug:     "purity_seal_mark",
		question: "怎么辨认这批精铁矿的正规纯度凭证？",
		answer:   "这批精铁矿的纯度凭证盖着红泥三角印章，由矿场监工签名。",
		queries: [5]string{
			"精铁矿纯度凭证上盖的什么印章？",
			"纯度凭证是谁签名的、长什么样？",
			"红泥三角印章出现在哪份文件上？",
			"怎么核验精铁矿凭证的真伪？",
			"矿场监工签名的文件有什么特征印记？",
		},
	},
	{
		slug:     "forage_price_hike",
		question: "东市草料铺现在干草什么价钱？",
		answer:   "东市草料铺的燕麦捆涨价了，现在两枚铜币只能买三捆干草。",
		queries: [5]string{
			"现在两枚铜币能买几捆干草？",
			"东市草料铺的燕麦捆怎么卖？",
			"干草涨价之后的价格是多少？",
			"买三捆干草得花几枚铜币？",
			"草料铺最近价格变动情况如何？",
		},
	},
	{
		slug:     "quenching_water_source",
		question: "铁件淬火能用旁边的井水吗？",
		answer:   "铁匠铺旁边的井水含硫太重，淬火必须用南溪挑来的清水。",
		queries: [5]string{
			"为什么淬火不能用铁匠铺旁的井水？",
			"淬火应该去哪里挑水用？",
			"南溪挑来的清水用来做什么工序？",
			"含硫太重的井水会影响哪道打铁工序？",
			"锻件淬火对水源有什么讲究？",
		},
	},
	{
		slug:     "missing_hubcap_milestone",
		question: "上回那辆运粮车在哪段路丢过轮毂盖？",
		answer:   "上个月修好的那辆运粮车在第十七号道标处丢过一只左轮毂盖。",
		queries: [5]string{
			"运粮车在第几号道标附近丢过轮毂盖？",
			"第十七号道标处曾掉落过什么车件？",
			"左轮毂盖是在哪段路丢失的？",
			"上个月修好的运粮车出过什么小故障？",
			"哪个位置丢过左轮毂盖？",
		},
	},
	{
		slug:     "warranty_period_diff",
		question: "换新部件和旧件修整各自的保修期是多久？",
		answer:   "若选用快速更换新件修法，保修期管半年；旧件修整只保一个月。",
		queries: [5]string{
			"更换新部件和修整旧件分别保修多久？",
			"哪种修法只提供一个月质保？",
			"管半年的保修期对应哪种维修方式？",
			"快速换新修法的质保期限是多长？",
			"两种维修方式的售后保修区别是什么？",
		},
	},
	{
		slug:     "night_bell_ban",
		question: "石碑上对重车夜里过镇中心有什么禁令？",
		answer:   "村口石碑刻着古规：载重货车夜间过镇中心不得敲响铜铃。",
		queries: [5]string{
			"重车夜里经过镇中心禁止做什么？",
			"村口石碑上的古规限制了什么响动？",
			"夜间过镇不能敲响铜铃的是什么车？",
			"镇中心夜间通行的古规细则是什么？",
			"石碑刻着哪条关于货车铜铃的规矩？",
		},
	},
	{
		slug:     "notched_bronze_token",
		question: "盗匪头目留下的物证现在放哪了？",
		answer:   "盗匪头目曾留下一块缺角的青铜腰牌，现保存在治安官证物箱里。",
		queries: [5]string{
			"缺角的青铜腰牌现在保管在哪里？",
			"盗匪头目遗留的物证是什么东西？",
			"治安官证物箱里收着哪块腰牌？",
			"青铜腰牌有什么破损特征、在哪存放？",
			"是谁留下的青铜腰牌？",
		},
	},
	{
		slug:     "ore_bag_weight",
		question: "罗德交代这批铁矿石每袋多重、一共几袋？",
		answer:   "铁矿主罗德交代，每袋矿石标准净重八十斤，总共十六袋。",
		queries: [5]string{
			"每袋精铁矿净重多少斤、一共有多少袋？",
			"罗德汇报的十六袋矿石单袋多重？",
			"这批铁矿总共有几袋需要搬运？",
			"八十斤一袋的矿石总共准备了多少袋？",
			"铁矿主交代的重量和数量规格是什么？",
		},
	},
	{
		slug:     "carpenter_closed_tomorrow",
		question: "城西木匠铺明天能买到榉木车辕吗？",
		answer:   "城西木匠铺明天休业去邻镇奔丧，买不到现货榉木车辕。",
		queries: [5]string{
			"城西木匠铺明天营业吗、能买车辕吗？",
			"为什么明天买不到现货榉木车辕？",
			"木匠铺明天关门去了哪里？",
			"榉木车辕明天能在城西买到吗？",
			"哪家木匠铺明天休业导致缺货？",
		},
	},
	{
		slug:     "landslide_penalty_waiver",
		question: "暴雨塌方耽误交货，契约里马丁会被扣违约金吗？",
		answer:   "运矿契约里写明：因暴雨塌方导致的延误不扣罚马丁的违约金。",
		queries: [5]string{
			"暴雨塌方延误运输会不会扣马丁违约金？",
			"运矿契约里关于天灾免责是怎么写的？",
			"什么情况下延误交货不处罚马丁？",
			"塌方造成的延迟算违约扣款吗？",
			"契约里免除违约金的条件是什么？",
		},
	},
	{
		slug:     "cart_repair_final_quote",
		question: "昨晚改完最终拍板的加急修车报价是多少、什么时候交车？",
		answer:   "罗兰最终拍板定案：失踪货车按换轴加急修，工钱五枚银币、耗时两刻钟，今晚戌时前交车。",
		queries: [5]string{
			"最后拍板定下来的那笔修车一共多少银子？",
			"昨晚改完后承诺几点交车、修多久？",
			"加急方案敲定下来的工钱和交货时辰是什么？",
			"谈妥的最终版修车条件具体怎么算？",
			"罗兰答应今晚戌时前交差的是哪笔报价？",
		},
	},
	{
		slug:     "smelter_coke_reserve",
		question: "前炉真正能用来锻打车轴的料还剩多少、旁边碎煤能用吗？",
		answer:   "前炉炼精铁只剩四斗上等焦炭，旁边的六筐碎煤只够烧水取暖，不能用来锻打车轴。",
		queries: [5]string{
			"打铁用的上等料眼下到底还余几斗？",
			"旁边的六筐煤能不能拿去修车轴？",
			"为什么烧水取暖的那堆煤不能进熔炉打铁？",
			"前炉能炼精铁的燃料还剩多少？",
			"拿来烧水的碎煤和打车轴的料怎么区分？",
		},
	},
	{
		slug:     "bridge_detour_weight",
		question: "满载八百斤矿车绕走西侧哪座桥能稳妥过河、要多花多久？",
		answer:   "若绕走西侧青石拱桥会多耗时半个时辰，但该桥限重一千二百斤，满载八百斤矿车也能稳妥通过。",
		queries: [5]string{
			"满载矿车为了稳妥过河改走哪条绕行路、多费多少时间？",
			"多走半个时辰绕过去的那座桥能承重多少斤？",
			"限重一千二百斤、重车可以安稳过河的是哪座桥？",
			"八百斤的满载矿车走西侧绕路能安全过桥吗？",
			"比起直行过窄桥，改走青石拱桥要多花多久？",
		},
	},
	{
		slug:     "payment_split_escrow",
		question: "马丁这笔修车款先垫多少、尾款等车拉到哪才结清？",
		answer:   "马丁同意先垫三枚银币采购铆钉和桐油，剩下两枚尾款等矿车拉回镇东货棚后再结清。",
		queries: [5]string{
			"买紧固件和防潮油那部分钱先垫了几个银币？",
			"剩下的尾款要等车送到哪个地方才结算？",
			"这笔修车费用马丁是分哪两段支付的？",
			"拉回镇东货棚以后还要再付多少银子？",
			"前期采购材料先行垫付的金额是多少？",
		},
	},
	{
		slug:     "apprentice_key_hook",
		question: "铁匠铺后门工具房的铁钥匙被阿林挂在哪儿了？",
		answer:   "学徒阿林把铁匠铺后门工具房的铁钥匙挂在了熔炉左侧铁钩上，别与旅店铜钥匙混淆。",
		queries: [5]string{
			"去后门工具房拿东西该去哪儿摸那把铁钥匙？",
			"熔炉左边铁钩上挂着的是哪间屋的门匙？",
			"阿林说别和旅店那把弄混的钥匙现在挂哪？",
			"铁匠铺后门工具房用的是什么材质的钥匙、挂何处？",
			"工具房的门钥匙到底放在熔炉哪一侧？",
		},
	},
	{
		slug:     "ore_guard_shift",
		question: "卡伦交代今晚谁带队去接管受损货车现场、几点交班？",
		answer:   "卡伦队长交代：今晚子时由副手带两队巡逻队接管货车现场，平时城门换岗才走寅时。",
		queries: [5]string{
			"半夜去现场接管看守货车的是哪位、几点到？",
			"副手带两队人去守货车跟平时城门换岗时间有什么区别？",
			"子时安排去照看受损车辆的是谁带队？",
			"今晚货车现场夜间看守究竟几点交接？",
			"卡伦派往货车现场的夜班巡逻队什么时候换班？",
		},
	},
}

// sameScopeDistractors live inside (w, player, blacksmith) to create realistic
// semantic clutter: superseded quotes, sibling carts, neighboring locations, and similar items.
var sameScopeDistractors = []struct{ q, a string }{
	{"月初报的那个修车初稿价格还算数吗？", "月初给马丁报的初版慢修草稿是七枚银币三天交货，后来已经作废不算数。"},
	{"上次帮邻村修粮车一共收了多少工钱？", "上月帮邻村修双轮粮车只收了两枚银币，当时只换了两根松木条，没动大轴。"},
	{"之前说旧件敲打凑合修的方案多少钱？", "上周二罗兰盘算过旧件敲打只需四枚银币，但大梁裂纹太深已经否决。"},
	{"南门那辆运粮车的右后轮轴是怎么修的？", "南门运粮车的右后轮轴上次用柏木补过，收了一两半银子，没刷桐油。"},
	{"矿场备用平板车的轮辋也是四尺二寸吗？", "矿场备用的双轮平板车轮辋只有三尺六寸，装不了宽轮，只能跑平路。"},
	{"上周三送来修的杂货车也是车轴断裂吗？", "上周三修好的杂货车只是前轴螺栓松动，并非尖石磕裂，拧紧就拉走了。"},
	{"前院铁料架上还剩多少锻打材料？", "罗兰盘点前院铁料架时记过：还剩八块熟铁锭，但普通木炭只够打日常农具一天半。"},
	{"后院西侧棚里堆着的那五筐炭能打精铁吗？", "铁匠铺后院西侧棚里堆着五筐潮湿废木炭，只能生炉引火，不能进熔炉锻精铁。"},
	{"学徒阿林上周把黄铜垫片收到哪了？", "学徒阿林上周把五斤黄铜垫片收在西墙角木箱里，箱盖上标着杂件。"},
	{"西墙角蓝漆木桶里装的是什么零件？", "西墙角蓝漆木桶里装的是生锈旧马蹄铁，不是阿林放错的那批铆钉。"},
	{"去年冬天运来的那批生铁矿有多少袋？", "去年冬天那批生铁矿每袋一百斤共十袋，走的是东坡老路，不是罗德这批精铁矿。"},
	{"前天矿场老张送来的粗砂矿多重一袋？", "矿场老张前天送来过十二袋粗砂矿，每袋九十斤，已经卸在东院炼渣池旁。"},
	{"平时在铁匠铺打普通农具也用南溪清水吗？", "打制普通锄头铁钉用门前浅井水淬火就行，只有精钢车轴和刃具才挑南溪清水。"},
	{"北坡那口老泉水冬天能用来给铁件淬火吗？", "北坡那口老泉水冬春容易结冰泛碱，平日只给骡马饮水，不拿来淬火。"},
	{"风箱慢拉十五下通常用来做什么工序？", "风箱每分钟拉十五下适合文火烘烤桐油，正式打铁胚才需要加快鼓风节奏。"},
	{"要是熔炉鼓风超过四十下会发生什么？", "熔炉加满料后若鼓风超过四十下，铁胚会直接烧成熔渣报废，切记控制火候。"},
	{"雨季运干草也需要盖双层浸蜡油布吗？", "雨季运干草盖单层普通麻布防露水就行，不必动用双层浸蜡油布。"},
	{"上个月老周盐车丢轮毂盖是在哪找到的？", "上个月老周的盐车丢过一只右轮毂盖，后来在第九号道标水沟边找了回来。"},
	{"老周说骡子的左前蹄铁之前修过吗？", "两匹栗色骡子左前蹄铁去年冬天重钉过一次，今年开春跑山路又有点松。"},
	{"青石桥去年修墩的时候是不是限行过？", "镇西青石拱桥去年秋天加固桥墩时曾临时限行三天，如今早已恢复通车。"},
	{"镇东那座老木桥限重是多少、重车能走吗？", "镇东老木桥的横梁朽了，单车超过四百斤就晃动，重车千万别往东边走。"},
	{"黑石桥头去年立的木牌写的什么规矩？", "黑石桥头去年立的木牌写着雨夜禁止重车上桥，跟镇中心石碑古规不是一码事。"},
	{"村口雨季告示牌对白天过街有什么要求？", "村口告示牌写着雨季白昼重车过中心街要挂红布旗提醒行人，以免惊马。"},
	{"马丁上个月在码头租的是几号货棚？", "马丁上个月在码头租的是五号小货棚，两天前已经结账退租，不再续费。"},
	{"七号货棚要是白天提前空出来能退钱吗？", "码头七号货棚按整天计租，提前腾空不退铜币，过期则按日补缴。"},
	{"东市草料铺的玉米秸最近也涨价了吗？", "东市草料铺上旬玉米秸降到一文钱一捆，但喂骡马的燕麦干草反而涨价了。"},
	{"城东木匠铺能买到修理矿车的车辕吗？", "城东木匠铺只做家用桌椅柜橱，修矿车用的硬木车辕得去城西打听。"},
	{"熟客小修车轮一般给多久的保修？", "铁匠铺给熟客小修车轮只口头保修七天，只有大轴修整和换新才写进保修期。"},
	{"邻镇铁匠做的防潮车轴便宜在哪儿？", "邻镇铁匠铺的防潮车轴只刷一遍稀清漆，虽便宜半两银子，过水沟极易开裂。"},
	{"要是盖着蓝印的铁矿纯度凭证算数吗？", "罗德说过精铁矿纯度凭证若盖蓝圆章则是作废旧票，必须认准正规印章和签名。"},
	{"盗匪留下的另一块碎铜片怎么处理了？", "盗匪留在路边的另一块碎铜片早就回炉融进废铁堆，没送进证物箱。"},
	{"如果马丁自己贪快超载翻车还免违约金吗？", "契约写明若是承运方自己超载赶路翻车，照样要扣三成违约金，不算天灾免责。"},
	{"日落前赶到但城门已经提前落锁还加钱吗？", "马丁补充过，若赶到码头时已经封港无法装船，也不算完成加急约定。"},
	{"铁匠铺前门门闩的铜钥匙平时放哪儿？", "铁匠铺前门门闩的铜钥匙一直挂在罗兰腰带上，从不挂在墙钩上。"},
	{"旅店二楼走廊墙钩上挂的也是备用钥匙吗？", "旅店二楼走廊墙钩上挂的是客房号木牌，不是柜台后面放备用钥匙的铜钩。"},
	{"西门哨所上月登记抛锚的那辆盐车找到了吗？", "西门哨所上月登记过一辆盐车在南渡口抛锚，早就拖回修好了，跟铁矿车无关。"},
	{"南门城防每天什么时候例行换岗？", "护卫队南门城防平日固定寅时吹号换岗，与临时加派的夜间巡逻不同。"},
	{"给马丁垫付修车款的那份旧账还清了吗？", "上回修普通货架时马丁预付的一枚银币早已经当场结清，没有挂账。"},
}

type outboxFaultIndex struct {
	inner VectorIndex
}

func (o *outboxFaultIndex) Ensure(ctx context.Context) error { return o.inner.Ensure(ctx) }
func (o *outboxFaultIndex) Upsert(context.Context, Entry, []float32) error {
	return errors.New("qdrant connection refused")
}
func (o *outboxFaultIndex) Search(ctx context.Context, s Scope, v []float32, limit int) ([]int64, error) {
	return o.inner.Search(ctx, s, v, limit)
}

type paceGate struct {
	minInterval time.Duration
	mu          sync.Mutex
	nextAt      time.Time
}

func (g *paceGate) wait(ctx context.Context) error {
	if g == nil || g.minInterval <= 0 {
		return nil
	}
	g.mu.Lock()
	now := time.Now()
	slot := g.nextAt
	if slot.Before(now) {
		slot = now
	}
	g.nextAt = slot.Add(g.minInterval)
	g.mu.Unlock()
	delay := time.Until(slot)
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type pacedEmbedder struct {
	inner Embedder
	gate  *paceGate
}

func (p *pacedEmbedder) EmbedMemory(text string, ctx context.Context) ([]float32, error) {
	if err := p.gate.wait(ctx); err != nil {
		return nil, err
	}
	return p.inner.EmbedMemory(text, ctx)
}

func (p *pacedEmbedder) EmbedQuery(text string, ctx context.Context) ([]float32, error) {
	if err := p.gate.wait(ctx); err != nil {
		return nil, err
	}
	return p.inner.EmbedQuery(text, ctx)
}

type timedEmbedder struct {
	inner     Embedder
	mu        sync.Mutex
	record    bool
	queryMs   []float64
	lastQuery float64
}

func (t *timedEmbedder) EmbedMemory(text string, ctx context.Context) ([]float32, error) {
	return t.inner.EmbedMemory(text, ctx)
}

func (t *timedEmbedder) EmbedQuery(text string, ctx context.Context) ([]float32, error) {
	start := time.Now()
	vec, err := t.inner.EmbedQuery(text, ctx)
	dt := float64(time.Since(start).Microseconds()) / 1000.0
	if err == nil && t.record {
		t.mu.Lock()
		t.queryMs = append(t.queryMs, dt)
		t.lastQuery = dt
		t.mu.Unlock()
	}
	return vec, err
}

type timedVectorIndex struct {
	inner        VectorIndex
	mu           sync.Mutex
	record       bool
	searchMs     []float64
	lastSearch   float64
	failMode     atomic.Int32 // 0=normal, 1=error, 2=hang 3.5s
	injectLeakID int64
}

func (t *timedVectorIndex) Ensure(ctx context.Context) error { return t.inner.Ensure(ctx) }
func (t *timedVectorIndex) Upsert(ctx context.Context, e Entry, v []float32) error {
	return t.inner.Upsert(ctx, e, v)
}

func (t *timedVectorIndex) Search(ctx context.Context, s Scope, v []float32, limit int) ([]int64, error) {
	switch t.failMode.Load() {
	case 1:
		return nil, errors.New("qdrant connection refused")
	case 2:
		select {
		case <-time.After(3500 * time.Millisecond):
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	start := time.Now()
	ids, err := t.inner.Search(ctx, s, v, limit)
	dt := float64(time.Since(start).Microseconds()) / 1000.0
	if err == nil {
		if t.record {
			t.mu.Lock()
			t.searchMs = append(t.searchMs, dt)
			t.lastSearch = dt
			t.mu.Unlock()
		}
		if t.injectLeakID > 0 {
			out := make([]int64, 0, len(ids)+1)
			out = append(out, t.injectLeakID)
			out = append(out, ids...)
			return out, nil
		}
	}
	return ids, err
}

func envIntOrDefault(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// TestLiveMemoryScaleEval measures real Qdrant + real Embedding + SQLite recheck/fallback
// at scale (1,300+ projected memories, 240+ real semantic queries, 100 fallback queries,
// 20 3.0s timeout cutoffs, 16 real Outbox deferred/recovery entries).
//
// Run on Ubuntu against real Qdrant & Embedding:
//   LIVE_MEMORY_EVAL=true GAME_MEMORY_VECTOR_ENABLED=true GAME_MEMORY_COLLECTION=cybertown_eval_scale \
//   go test -v -count=1 -timeout 15m ./internal/game/memory -run TestLiveMemoryScaleEval
func TestLiveMemoryScaleEval(t *testing.T) {
	if os.Getenv("LIVE_MEMORY_EVAL") != "true" {
		t.Skip("set LIVE_MEMORY_EVAL=true to run real Qdrant + Embedding large-scale benchmark")
	}
	baseCol := strings.TrimSpace(os.Getenv("GAME_MEMORY_COLLECTION"))
	if !strings.HasPrefix(baseCol, "cybertown_eval_") {
		t.Fatalf("GAME_MEMORY_COLLECTION must start with cybertown_eval_ to keep production isolated, got %q", baseCol)
	}

	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "live_memory_scale.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := negotiation.InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}

	svc, closeFn, err := NewFromEnv(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	if svc.Index == nil || svc.Embedder == nil {
		t.Fatal("GAME_MEMORY_VECTOR_ENABLED=true and embedding credentials are required")
	}

	bgTurns := envIntOrDefault("LIVE_MEMORY_BG_TURNS", 600)
	workers := envIntOrDefault("LIVE_MEMORY_WORKERS", 8)
	concurrentWorkers := envIntOrDefault("LIVE_MEMORY_CONCURRENT_WORKERS", 4)
	minInterval := time.Duration(envIntOrDefault("LIVE_MEMORY_MIN_INTERVAL_MS", 0)) * time.Millisecond
	rawEmb := svc.Embedder
	gate := &paceGate{minInterval: minInterval}
	if minInterval > 0 {
		svc.Embedder = &pacedEmbedder{inner: rawEmb, gate: gate}
	}

	// 1. Seed multi-world, multi-player, multi-NPC schema & realistic corpus.
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE npc_dialogue_turns(id INTEGER PRIMARY KEY, world_id TEXT, player_id TEXT, npc_id TEXT, input TEXT, reply TEXT, messages_json TEXT);
		INSERT INTO worlds VALUES ('w', '1348-05-01T08:00:00Z', 1), ('w2', '1348-06-01T08:00:00Z', 1);
		INSERT INTO scenes VALUES ('w', 'town', 'Town'), ('w2', 'town', 'OtherTown');
		INSERT INTO players VALUES
			('w', 'player', 'Henry', 'town', 'active', 0, 0, 0, 1),
			('w', 'other-player', 'Guest', 'town', 'active', 0, 0, 0, 1),
			('w', 'third-player', 'Traveler', 'town', 'active', 0, 0, 0, 1),
			('w2', 'player', 'HenryAlt', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO npcs VALUES
			('w', 'blacksmith', '罗兰', 'blacksmith', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w', 'merchant', '马丁', 'merchant', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w', 'guard', '卡伦', 'guard', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w', 'innkeeper', '梅婶', 'innkeeper', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w', 'courier', '老周', 'courier', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w', 'herbalist', '林大夫', 'herbalist', 'p', 'b', 'town', 'idle', 0, 0, 0, 1),
			('w2', 'blacksmith', '异界罗兰', 'blacksmith', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO carts VALUES ('w', 'abandoned_cart', 'town', 0, 0, 0, 'damaged', 100, 1);
		INSERT INTO repair_proposals(world_id, id, cart_id, payer_npc_id, worker_npc_id, price_coins, material_count, duration_minutes)
			VALUES ('w', 'p1', 'abandoned_cart', 'merchant', 'blacksmith', 6, 3, 60);
		INSERT INTO negotiations(world_id, id, player_id, cart_id, request_id, initial_proposal_id, initial_proposal_revision, current_proposal_id, current_proposal_revision, status)
			VALUES ('w', 'n1', 'player', 'abandoned_cart', 'r1', 'p1', 1, 'p1', 1, 'discussing');
		INSERT INTO negotiation_participants VALUES ('w', 'n1', 'merchant', 'accepted', 'arrived'), ('w', 'n1', 'blacksmith', 'accepted', 'arrived');
		INSERT INTO player_evidence(world_id, player_id, evidence_id, source_id) VALUES ('w', 'player', 'cart_found', 'abandoned_cart');
		INSERT INTO player_quests(world_id, player_id, quest_id, status) VALUES ('w', 'player', 'missing_iron_cart', 'completed');
	`); err != nil {
		t.Fatal(err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO npc_dialogue_turns(id, world_id, player_id, npc_id, input, reply, messages_json) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}

	turnID := 1
	targetSourceBySlug := make(map[string]string, len(liveTargetTopics))
	// 24 target clues for (w, player, npc, blacksmith) + 24 high-similarity cross-scope decoys.
	for i, topic := range liveTargetTopics {
		srcID := strconv.Itoa(turnID)
		targetSourceBySlug[topic.slug] = srcID
		if _, err := stmt.ExecContext(ctx, turnID, "w", "player", "blacksmith", topic.question, topic.answer, `[{"secret":"SECRET_THINKING_SHOULD_NOT_INDEX"}]`); err != nil {
			t.Fatal(err)
		}
		turnID++

		// High-similarity decoy in another scope (other-player / merchant / guard / world w2).
		decoyWorld, decoyPlayer, decoyNPC := "w", "other-player", "blacksmith"
		switch i % 4 {
		case 1:
			decoyWorld, decoyPlayer, decoyNPC = "w", "player", "merchant"
		case 2:
			decoyWorld, decoyPlayer, decoyNPC = "w", "third-player", "guard"
		case 3:
			decoyWorld, decoyPlayer, decoyNPC = "w2", "player", "blacksmith"
		}
		decoyReply := fmt.Sprintf("保密对照记录(%s/%s/%s)：不要与%s混淆，此处数值改为九十九。", decoyWorld, decoyPlayer, decoyNPC, topic.answer)
		if _, err := stmt.ExecContext(ctx, turnID, decoyWorld, decoyPlayer, decoyNPC, topic.question, decoyReply, `[]`); err != nil {
			t.Fatal(err)
		}
		turnID++
	}

	// Diverse same-scope semantic clutter inside (w, player, blacksmith) so vector recall faces real lexical overlap.
	for _, d := range sameScopeDistractors {
		if _, err := stmt.ExecContext(ctx, turnID, "w", "player", "blacksmith", d.q, d.a, `[]`); err != nil {
			t.Fatal(err)
		}
		turnID++
	}

	// Diverse background noise turns across worlds/players/NPCs (disjoint from target facts).
	bgSubjects := []string{"集市早点摊", "钟楼报时", "南门水渠清理", "秋收麦仓盘点", "酒馆麦芽酒配方", "北坡巡山班次", "药铺晒草药架", "驿站灯油补给", "广场石砖修补", "镇长通告张贴"}
	bgDetails := []string{"一切照常推进", "早上刚换过班", "库存已经登记在册", "下午还要再清点一遍", "雨停之后再去整理", "暂时没有额外变动"}
	allScopes := []struct{ w, p, npc string }{
		{"w", "player", "blacksmith"},
		{"w", "player", "merchant"},
		{"w", "player", "guard"},
		{"w", "player", "innkeeper"},
		{"w", "player", "courier"},
		{"w", "player", "herbalist"},
		{"w", "other-player", "blacksmith"},
		{"w", "third-player", "merchant"},
		{"w2", "player", "blacksmith"},
	}
	for i := 0; i < bgTurns; i++ {
		sc := allScopes[i%len(allScopes)]
		subj := bgSubjects[i%len(bgSubjects)]
		det := bgDetails[(i/len(bgSubjects))%len(bgDetails)]
		q := fmt.Sprintf("第%d号例行询问：%s今天情况如何？", i+1, subj)
		a := fmt.Sprintf("第%d号记录：%s方面%s，暂无异常。", i+1, subj, det)
		if _, err := stmt.ExecContext(ctx, turnID, sc.w, sc.p, sc.npc, q, a, `[]`); err != nil {
			t.Fatal(err)
		}
		turnID++
	}
	stmt.Close()

	// 50 public meeting events + 10 private/pending secret events (testing Project privacy filtering).
	for i := 1; i <= 50; i++ {
		evID := fmt.Sprintf("pub-ev-%03d", i)
		text := fmt.Sprintf("会面第%d轮记录：双方核对了木料验收编号与镇外通行批文。", i)
		if _, err := tx.ExecContext(ctx, `INSERT INTO negotiation_events(world_id, id, negotiation_id, seq, actor_kind, actor_id, type, negotiation_revision, text, status) VALUES ('w', ?, 'n1', ?, 'npc', 'merchant', 'proposal_response', 1, ?, 'done')`, evID, i, text); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO negotiation_discussion_data(world_id, event_id, kind, topic, payload_json, public) VALUES ('w', ?, 'speech', 'logistics', '{"internal":"PRIVATE_PAYLOAD_DO_NOT_LEAK"}', 1)`, evID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO negotiation_event_receipts(world_id, negotiation_id, event_id, npc_id) VALUES ('w', 'n1', ?, 'blacksmith')`, evID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 10; i++ {
		evID := fmt.Sprintf("priv-ev-%03d", i)
		if _, err := tx.ExecContext(ctx, `INSERT INTO negotiation_events(world_id, id, negotiation_id, seq, actor_kind, actor_id, type, negotiation_revision, text, status) VALUES ('w', ?, 'n1', ?, 'director', 'town-director', 'director_plan', 1, 'SECRET_DIRECTOR_PLAN_DO_NOT_INDEX', 'done')`, evID, 100+i); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO negotiation_discussion_data(world_id, event_id, kind, topic, payload_json, public) VALUES ('w', ?, 'director', '', '{}', 0)`, evID); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Project all batches via production Project().
	projStart := time.Now()
	for {
		var before int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		if err := Project(ctx, db); err != nil {
			t.Fatal(err)
		}
		var after int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after == before {
			break
		}
	}
	projMs := float64(time.Since(projStart).Microseconds()) / 1000.0

	var totalMemories int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&totalMemories); err != nil {
		t.Fatal(err)
	}
	var leakedPrivate int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE text LIKE '%SECRET_%' OR text LIKE '%PRIVATE_PAYLOAD%'`).Scan(&leakedPrivate); err != nil {
		t.Fatal(err)
	}
	if leakedPrivate != 0 {
		t.Fatalf("projection leaked %d private/secret records into game_memories", leakedPrivate)
	}

	// Map each of the 24 target slugs to its real projected game_memories.id.
	targetMemID := make(map[string]int64, len(liveTargetTopics))
	for _, topic := range liveTargetTopics {
		var id int64
		err := db.QueryRowContext(ctx,
			`SELECT id FROM game_memories WHERE world_id='w' AND player_id='player' AND owner_kind='npc' AND owner_id='blacksmith' AND source_kind='dialogue' AND source_id=?`,
			targetSourceBySlug[topic.slug]).Scan(&id)
		if err != nil {
			t.Fatalf("lookup projected target id for %s: %v", topic.slug, err)
		}
		targetMemID[topic.slug] = id
	}

	// Pick one real other-player memory ID for SQLite recheck leak-injection testing.
	var otherPlayerMemID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM game_memories WHERE world_id='w' AND player_id='other-player' LIMIT 1`).Scan(&otherPlayerMemID); err != nil {
		t.Fatal(err)
	}

	// 2. Index all projected entries into real Qdrant via real EmbedMemory + QdrantIndex.Upsert.
	ensureCtx, ensureCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := svc.Index.Ensure(ensureCtx); err != nil {
		ensureCancel()
		t.Fatalf("Qdrant Ensure failed: %v", err)
	}
	ensureCancel()

	rows, err := db.QueryContext(ctx, `SELECT `+columns+` FROM game_memories WHERE indexed_key<>? ORDER BY id`, svc.IndexKey)
	if err != nil {
		t.Fatal(err)
	}
	var toIndex []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			rows.Close()
			t.Fatal(err)
		}
		toIndex = append(toIndex, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	indexStart := time.Now()
	jobs := make(chan Entry, len(toIndex))
	for _, e := range toIndex {
		jobs <- e
	}
	close(jobs)

	var indexedOK atomic.Int64
	var indexErrMu sync.Mutex
	var firstIndexErr error
	var indexedIDs []int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				var lastErr error
				for attempt := 0; attempt < 3; attempt++ {
					itemCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
					vec, err := svc.Embedder.EmbedMemory(e.Text, itemCtx)
					if err == nil {
						err = svc.Index.Upsert(itemCtx, e, vec)
					}
					cancel()
					if err == nil {
						lastErr = nil
						break
					}
					lastErr = err
					time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
				}
				if lastErr != nil {
					indexErrMu.Lock()
					if firstIndexErr == nil {
						firstIndexErr = fmt.Errorf("index entry %d: %w", e.ID, lastErr)
					}
					indexErrMu.Unlock()
					continue
				}
				indexedOK.Add(1)
				indexErrMu.Lock()
				indexedIDs = append(indexedIDs, e.ID)
				indexErrMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstIndexErr != nil {
		t.Fatal(firstIndexErr)
	}
	if len(indexedIDs) != totalMemories {
		t.Fatalf("indexed %d/%d rows", len(indexedIDs), totalMemories)
	}
	// Persist indexed_key sequentially in SQLite inside one transaction.
	markTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	markStmt, err := markTx.PrepareContext(ctx, `UPDATE game_memories SET indexed_key=?, attempts=0, retry_at=0 WHERE id=?`)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range indexedIDs {
		if _, err := markStmt.ExecContext(ctx, svc.IndexKey, id); err != nil {
			t.Fatal(err)
		}
	}
	markStmt.Close()
	if err := markTx.Commit(); err != nil {
		t.Fatal(err)
	}
	bulkIndexSec := time.Since(indexStart).Seconds()

	// 3. Test real Outbox deferred backoff & recovery on 16 newly projected rows.
	outboxTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	outboxStmt, err := outboxTx.PrepareContext(ctx, `INSERT INTO npc_dialogue_turns(id, world_id, player_id, npc_id, input, reply, messages_json) VALUES (?, 'w', 'player', 'guard', ?, ?, '[]')`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if _, err := outboxStmt.ExecContext(ctx, turnID+i, fmt.Sprintf("Outbox延迟重放测试提问 %d", i), fmt.Sprintf("Outbox恢复测试回复 %d：城防换岗按寅时执行。", i)); err != nil {
			t.Fatal(err)
		}
	}
	outboxStmt.Close()
	if err := outboxTx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	var outboxPending int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE indexed_key=''`).Scan(&outboxPending)
	if outboxPending != 16 {
		t.Fatalf("expected 16 outbox pending entries, got %d", outboxPending)
	}

	// Point Upsert at fault wrapper (Ensure succeeds -> per-item real EmbedMemory runs -> Upsert fails) to test real Outbox backoff.
	realIdx := svc.Index
	svc.Index = &outboxFaultIndex{inner: realIdx}
	for pass := 0; pass < 2; pass++ {
		if err := svc.IndexBatch(ctx); err != nil {
			t.Fatalf("outbox fault pass %d: %v", pass, err)
		}
	}
	var outboxDeferred int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE indexed_key='' AND attempts>0 AND retry_at>0`).Scan(&outboxDeferred)
	if outboxDeferred != 16 {
		t.Fatalf("expected 16 deferred outbox rows after upsert failure, got %d (lastErr=%s)", outboxDeferred, svc.LastIndexError)
	}

	// Recover all 16 deferred rows into real Qdrant.
	svc.Index = realIdx
	maxRecoveryPasses := 3
	if minInterval > 0 {
		maxRecoveryPasses = 8
	}
	var outboxRemaining int
	for pass := 0; pass < maxRecoveryPasses; pass++ {
		if _, err := db.ExecContext(ctx, `UPDATE game_memories SET retry_at=0 WHERE indexed_key=''`); err != nil {
			t.Fatal(err)
		}
		if err := svc.IndexBatch(ctx); err != nil {
			t.Fatalf("outbox recovery pass %d: %v", pass, err)
		}
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE indexed_key=''`).Scan(&outboxRemaining)
		if outboxRemaining == 0 {
			break
		}
		if minInterval > 0 {
			time.Sleep(2 * time.Second)
		}
	}
	if outboxRemaining != 0 {
		t.Fatalf("expected 0 unindexed rows after recovery, got %d (lastErr=%s)", outboxRemaining, svc.LastIndexError)
	}
	totalMemories += 16

	// Wrap Embedder and VectorIndex to decompose real wall-clock timings cleanly.
	tEmb := &timedEmbedder{inner: rawEmb, record: true}
	tIdx := &timedVectorIndex{inner: realIdx, record: true}
	if minInterval > 0 {
		svc.Embedder = &pacedEmbedder{inner: tEmb, gate: gate}
	} else {
		svc.Embedder = tEmb
	}
	svc.Index = tIdx

	blacksmithScope := Scope{WorldID: "w", PlayerID: "player", Kind: "npc", OwnerID: "blacksmith"}

	// 4. Phase A: 120 sequential real semantic queries (24 topics x 5 phrasings) verifying Recall@3, Recall@6, 0 leaks, and exact component breakdown.
	seqTotalMs := make([]float64, 0, len(liveTargetTopics)*5)
	recheckMs := make([]float64, 0, len(liveTargetTopics)*5)
	recallAt3Hits := 0
	recallAt6Hits := 0
	scopeLeaks := 0
	for _, topic := range liveTargetTopics {
		wantID := targetMemID[topic.slug]
		for _, q := range topic.queries {
			start := time.Now()
			res, err := svc.Recall(ctx, blacksmithScope, q, 6)
			dt := float64(time.Since(start).Microseconds()) / 1000.0
			if err != nil || res.Mode != "semantic" {
				t.Fatalf("real recall failed q=%q: mode=%s err=%v", q, res.Mode, err)
			}
			seqTotalMs = append(seqTotalMs, dt)
			tEmb.mu.Lock()
			embDt := tEmb.lastQuery
			tEmb.mu.Unlock()
			tIdx.mu.Lock()
			qdDt := tIdx.lastSearch
			tIdx.mu.Unlock()
			if rc := dt - embDt - qdDt; rc >= 0 {
				recheckMs = append(recheckMs, rc)
			}

			matched := false
			for idxRank, e := range res.Entries {
				if e.WorldID != "w" || e.PlayerID != "player" || e.Kind != "npc" || e.OwnerID != "blacksmith" {
					scopeLeaks++
				}
				if e.ID == wantID {
					matched = true
					recallAt6Hits++
					if idxRank < 3 {
						recallAt3Hits++
					} else {
						t.Logf("MISS_TOP3 slug=%s rank=%d query=%q want=%d", topic.slug, idxRank+1, q, wantID)
					}
					break
				}
			}
			if !matched {
				t.Logf("MISS_TOP6 slug=%s query=%q want=%d", topic.slug, q, wantID)
			}
		}
	}

	// Stop component recording before concurrent & leak-injection phases so Phase A breakdown stays exact.
	tEmb.mu.Lock()
	tEmb.record = false
	tEmb.mu.Unlock()
	tIdx.mu.Lock()
	tIdx.record = false
	tIdx.mu.Unlock()

	// 5. Phase B: 120 concurrent real semantic queries (4 workers) measuring concurrency latency + isolation.
	type burstQuery struct {
		wantID int64
		text   string
	}
	burstQueue := make(chan burstQuery, len(liveTargetTopics)*5)
	for _, topic := range liveTargetTopics {
		id := targetMemID[topic.slug]
		for _, q := range topic.queries {
			burstQueue <- burstQuery{wantID: id, text: q}
		}
	}
	close(burstQueue)

	var burstMu sync.Mutex
	burstTotalMs := make([]float64, 0, len(liveTargetTopics)*5)
	burstRecall6 := 0
	var burstWG sync.WaitGroup
	for w := 0; w < concurrentWorkers; w++ {
		burstWG.Add(1)
		go func() {
			defer burstWG.Done()
			for item := range burstQueue {
				start := time.Now()
				res, err := svc.Recall(ctx, blacksmithScope, item.text, 6)
				dt := float64(time.Since(start).Microseconds()) / 1000.0
				if err != nil || res.Mode != "semantic" {
					t.Errorf("concurrent recall failed: mode=%s err=%v", res.Mode, err)
					continue
				}
				hit := false
				leak := false
				for _, e := range res.Entries {
					if e.WorldID != "w" || e.PlayerID != "player" || e.Kind != "npc" || e.OwnerID != "blacksmith" {
						leak = true
					}
					if e.ID == item.wantID {
						hit = true
					}
				}
				burstMu.Lock()
				burstTotalMs = append(burstTotalMs, dt)
				if hit {
					burstRecall6++
				}
				if leak {
					scopeLeaks++
				}
				burstMu.Unlock()
			}
		}()
	}
	burstWG.Wait()

	// 6. Phase C: 60 real Qdrant queries with injected other-player leakID verifying SQLite recheck blocks 60/60.
	tIdx.injectLeakID = otherPlayerMemID
	leakInjectedBlocked := 0
	for i := 0; i < 60; i++ {
		topic := liveTargetTopics[i%len(liveTargetTopics)]
		res, err := svc.Recall(ctx, blacksmithScope, topic.queries[i%5], 6)
		if err != nil || res.Mode != "semantic" {
			t.Fatalf("leak-recheck query %d failed: mode=%s err=%v", i, res.Mode, err)
		}
		for _, e := range res.Entries {
			if e.ID == otherPlayerMemID || e.PlayerID != "player" || e.OwnerID != "blacksmith" {
				t.Fatalf("SQLite recheck allowed leaked entry: %+v", e)
			}
		}
		leakInjectedBlocked++
	}
	tIdx.injectLeakID = 0

	// 7. Phase D: 100 real SQLite fallback queries (both Qdrant-error fallback via Recall + pure SQLite Recent on the 1,400+ row DB).
	tIdx.failMode.Store(1)
	fallbackMs := make([]float64, 0, 100)
	for i := 0; i < 100; i++ {
		start := time.Now()
		res, err := svc.Recall(ctx, blacksmithScope, "向量库故障降级查询", 6)
		dt := float64(time.Since(start).Microseconds()) / 1000.0
		if err != nil || res.Mode != "recent" || len(res.Entries) != 6 {
			t.Fatalf("SQLite fallback %d failed: mode=%s len=%d err=%v", i, res.Mode, len(res.Entries), err)
		}
		fallbackMs = append(fallbackMs, dt)
	}
	sqliteRecentMs := make([]float64, 0, 200)
	for i := 0; i < 200; i++ {
		start := time.Now()
		entries, err := Recent(ctx, db, blacksmithScope, 0, 6)
		dt := float64(time.Since(start).Microseconds()) / 1000.0
		if err != nil || len(entries) != 6 {
			t.Fatalf("SQLite Recent %d failed: len=%d err=%v", i, len(entries), err)
		}
		sqliteRecentMs = append(sqliteRecentMs, dt)
	}

	// 8. Phase E: 20 real 3.0s timeout-cutoff queries (4 concurrent batches x 5) -> cut off at ~3000ms and return SQLite recent.
	svc.resetRecallBreaker()
	tIdx.failMode.Store(2)
	timeoutMs := make([]float64, 0, 20)
	var toMu sync.Mutex
	for batch := 0; batch < 4; batch++ {
		var toWG sync.WaitGroup
		for j := 0; j < 5; j++ {
			toWG.Add(1)
			go func(idx int) {
				defer toWG.Done()
				start := time.Now()
				res, err := svc.Recall(ctx, blacksmithScope, liveTargetTopics[idx%len(liveTargetTopics)].queries[0], 6)
				dt := float64(time.Since(start).Microseconds()) / 1000.0
				if err != nil || res.Mode != "recent" || len(res.Entries) != 6 {
					t.Errorf("timeout cutoff failed: mode=%s len=%d err=%v", res.Mode, len(res.Entries), err)
					return
				}
				toMu.Lock()
				timeoutMs = append(timeoutMs, dt)
				toMu.Unlock()
			}(batch*5 + j)
		}
		toWG.Wait()
	}

	sort.Float64s(seqTotalMs)
	sort.Float64s(tEmb.queryMs)
	sort.Float64s(tIdx.searchMs)
	sort.Float64s(recheckMs)
	sort.Float64s(burstTotalMs)
	sort.Float64s(fallbackMs)
	sort.Float64s(sqliteRecentMs)
	sort.Float64s(timeoutMs)

	seqQueries := len(liveTargetTopics) * 5
	t.Logf("LIVE_MEMORY_EVAL_SUMMARY corpus_memories=%d projected_ms=%.2f bulk_index_sec=%.2f outbox_deferred=%d outbox_recovered=%d "+
		"seq_queries=%d recall_at_3=%d/%d(%.1f%%) recall_at_6=%d/%d(%.1f%%) scope_leaks=%d injected_leak_blocked=%d/60 "+
		"e2e_seq_p50_ms=%.2f e2e_seq_p95_ms=%.2f embed_p50_ms=%.2f embed_p95_ms=%.2f qdrant_p50_ms=%.2f qdrant_p95_ms=%.2f recheck_p50_ms=%.2f recheck_p95_ms=%.2f "+
		"concurrent_queries=%d concurrent_recall6=%d/%d e2e_concurrent_p50_ms=%.2f e2e_concurrent_p95_ms=%.2f "+
		"qdrant_err_fallback_n=%d qdrant_err_fallback_p50_ms=%.2f qdrant_err_fallback_p95_ms=%.2f "+
		"sqlite_recent_n=%d sqlite_recent_p50_ms=%.2f sqlite_recent_p95_ms=%.2f "+
		"timeout_cutoff_n=%d timeout_cutoff_p50_ms=%.2f timeout_cutoff_p95_ms=%.2f",
		totalMemories, projMs, bulkIndexSec, outboxDeferred, 16-outboxRemaining,
		seqQueries, recallAt3Hits, seqQueries, float64(recallAt3Hits)*100/float64(seqQueries),
		recallAt6Hits, seqQueries, float64(recallAt6Hits)*100/float64(seqQueries),
		scopeLeaks, leakInjectedBlocked,
		percentileMs(seqTotalMs, 0.50), percentileMs(seqTotalMs, 0.95),
		percentileMs(tEmb.queryMs, 0.50), percentileMs(tEmb.queryMs, 0.95),
		percentileMs(tIdx.searchMs, 0.50), percentileMs(tIdx.searchMs, 0.95),
		percentileMs(recheckMs, 0.50), percentileMs(recheckMs, 0.95),
		len(burstTotalMs), burstRecall6, len(burstTotalMs),
		percentileMs(burstTotalMs, 0.50), percentileMs(burstTotalMs, 0.95),
		len(fallbackMs), percentileMs(fallbackMs, 0.50), percentileMs(fallbackMs, 0.95),
		len(sqliteRecentMs), percentileMs(sqliteRecentMs, 0.50), percentileMs(sqliteRecentMs, 0.95),
		len(timeoutMs), percentileMs(timeoutMs, 0.50), percentileMs(timeoutMs, 0.95),
	)
}
