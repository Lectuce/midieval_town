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
			"后面院子里攒着的开炉燃料还能顶几天？",
			"后头那批炼铁用的炭够连轴打铁多久？",
			"眼下后院存着的燃料还能支撑几天不歇炉？",
			"照这阵子耗法，后面库里那批炭能撑几天？",
			"铁匠铺后头囤的那批炉料剩多少、能用几天？",
		},
	},
	{
		slug:     "axle_damage_cause",
		question: "货车左前轴到底是怎么断的？",
		answer:   "断掉的左前车轴是被暗沟里的尖石磕裂的，不是超载压坏。",
		queries: [5]string{
			"车头左前方那根受力杆究竟咋折的？",
			"是不是货压太重把前头大轴弄坏的？",
			"车轴折掉到底是压垮的还是路上撞的？",
			"前头那根轴真正坏掉的缘由是啥？",
			"路上哪处隐患把左前头那根轴磕出裂口了？",
		},
	},
	{
		slug:     "new_axle_spec",
		question: "重打一根新橡木车轴怎么收费、怎么做？",
		answer:   "新打一根橡木包铁车轴需要三两银子，且要刷两遍桐油防潮。",
		queries: [5]string{
			"要是重新打一根硬木包铁的杆子得花多少银钱？",
			"重造一根结实防潮的新车轴要做几道防潮工序、多少钱？",
			"换一根全新包铁木轴的工费和防潮做法是啥？",
			"新打车轴刷防潮油得刷几次、总价几两？",
			"重打这根木轴的报价和防潮处理怎么算？",
		},
	},
	{
		slug:     "west_gate_sighting",
		question: "西门哨所最后在哪看到失踪的货车？",
		answer:   "西门哨所记录：那辆失踪货车最后一次出现是在大雾前经过磨坊岔路。",
		queries: [5]string{
			"城西边守门的最后瞅见那车往哪条道拐了？",
			"天起大雾之前，丢掉的那辆车最后经过了哪块地界？",
			"岗哨登记簿上写着货车失踪前最后露面在哪？",
			"失踪前那车在大雾里最后穿过哪段岔口？",
			"西边卡口最后目击货车的地点是哪儿？",
		},
	},
	{
		slug:     "wheel_rim_size",
		question: "这辆货车的轮辋标准尺寸是多少？",
		answer:   "车轮标准轮辋直径是四尺二寸，备用窄轮装上去会卡住刹车闸。",
		queries: [5]string{
			"备着的那只窄轮子直接套上去行不行，正经轮圈多大？",
			"为什么不能拿窄轮救急，车轮标准直径是多少？",
			"这车原本配的轮圈有多大尺寸？",
			"套上窄轮会卡住车上哪个部件？",
			"正经车轮的直径规格和备用轮毛病分别是啥？",
		},
	},
	{
		slug:     "blackstone_bridge_limit",
		question: "前面那座黑石桥能承受多重的货车？",
		answer:   "黑石桥的木板年久失修，单车总重超过八百斤就会发出异响。",
		queries: [5]string{
			"前头那座发响的旧桥最多敢拉多沉过河？",
			"木板老化的那座石桥超过多少斤会吱呀响？",
			"拉重货过前面那座旧桥，重量底线是多少？",
			"九百斤的重车敢直接压上前面那座老桥吗？",
			"前面旧桥木板异响的承重临界点是多少斤？",
		},
	},
	{
		slug:     "double_freight_bonus",
		question: "马丁有没有说过赶在日落前装船会加钱？",
		answer:   "马丁私下托人带话：如果能赶在日落前装船，运费可以按双倍结算。",
		queries: [5]string{
			"天黑前赶到码头装船的话，东家给的跑腿费能翻倍不？",
			"东家托人捎话说的加急运费条件是啥时候送到？",
			"太阳落山前把货装上船，工钱怎么算？",
			"赶在天黑前交付能拿到双倍报酬是谁许诺的？",
			"提前装船运费翻番的约定具体啥要求？",
		},
	},
	{
		slug:     "warehouse_spare_key",
		question: "仓库铜锁的备用钥匙放在哪了？",
		answer:   "仓库铜锁的备用钥匙挂在旅店柜台后面第三排铜钩上。",
		queries: [5]string{
			"开库房那把备用的铜家伙，到底挂旅店哪个地方了？",
			"旅店柜台后头第几排钩子上吊着库房钥匙？",
			"要去开仓库铜锁，备用钥匙去哪儿摸？",
			"客栈柜台背后铜钩上挂的是哪把备用锁匙？",
			"哪一排铜钩能翻出仓库大门的备用钥匙？",
		},
	},
	{
		slug:     "mule_horseshoes",
		question: "老周说那两匹拉矿的骡子有什么毛病？",
		answer:   "老车夫老周说拉矿石的那两匹栗色骡子最近蹄铁松了，得先钉掌。",
		queries: [5]string{
			"拉重货那两头大家伙脚底出啥毛病了？",
			"老车夫提醒出发前得先给牲口修整哪儿？",
			"为什么这两头牲口没法直接拉矿、得先钉掌？",
			"蹄铁松动需要重新钉掌的是哪两头拉货牲口？",
			"老周交代拉矿前得先伺候好骡子什么毛病？",
		},
	},
	{
		slug:     "waxed_canvas_rain",
		question: "下雨走山路运铁矿要怎么防潮？",
		answer:   "雨季山路泥泞，铁矿袋必须蒙上双层浸蜡油布，否则容易受潮结块。",
		queries: [5]string{
			"雨季走烂泥山路拉货，怎么盖才能防湿结块？",
			"下大雨运这批矿石，车上要蒙几层防雨篷布？",
			"怕矿粉沾水受潮发硬，行车前得拿啥裹严实？",
			"阴雨天山道泥泞，货物防潮遮盖怎么弄？",
			"拉矿遇上连阴雨，用几层防水布盖着才稳当？",
		},
	},
	{
		slug:     "bellows_cadence",
		question: "打新件时风箱每分钟鼓风多少下最合适？",
		answer:   "熔炉最佳风箱鼓风频率是每分钟三十下，再快会把铁坯烧过火。",
		queries: [5]string{
			"开炉锻打那会儿，鼓风的拉杆一分钟扯几下正好？",
			"风口扯得太急超过定数，炉里铁料会出啥毛病？",
			"掌控熔炉火候，拉风设备每分钟什么节奏最稳？",
			"怎么拿捏打铁吹风的快慢才不至于把坯子烧坏？",
			"正常打铁胚时一分钟得拉多少下鼓风？",
		},
	},
	{
		slug:     "north_ridge_torches",
		question: "护卫队长对夜走北岭林道有什么要求？",
		answer:   "护卫队长卡伦要求押运铁矿经过北岭林道时至少配备两支火把。",
		queries: [5]string{
			"天黑后押货穿北边山林小道，最少要带几样照明家伙？",
			"护卫头领叮嘱走北边树林那段路必须配什么灯火？",
			"夜走山林押运这趟货，官兵规定的保命装备是啥？",
			"进北边林子之前为什么非得备够两份以上明火？",
			"卡伦对夜里走那片山林道的行车照明有啥硬话？",
		},
	},
	{
		slug:     "pier_shed_expiry",
		question: "码头七号货棚的租期什么时候到期、续租多少钱？",
		answer:   "商会在码头租的七号货棚今晚子时到期，延租一天要补四枚铜币。",
		queries: [5]string{
			"码头边东家租的那个囤货棚子啥时候到点？",
			"河边那间货棚想多延一天租期得加几枚铜子？",
			"今晚半夜就到期的那处码头棚屋续费怎么算？",
			"东家在河岸一共租了哪间棚子、延租什么价？",
			"补四个铜板能把码头边那间棚子的租约续几天？",
		},
	},
	{
		slug:     "misplaced_rivets",
		question: "学徒阿林把那十斤铆钉错放到哪去了？",
		answer:   "罗兰学徒阿林上周把十斤铆钉错放进了东墙角标着废铁的木桶。",
		queries: [5]string{
			"那批十斤重的紧固钉子被学徒误塞进哪个桶里了？",
			"东墙边标着废料的那只大木桶里压着啥紧俏物件？",
			"上周学徒手滑把修车用的铁钉倒哪去了？",
			"丢了的那十来斤铆接零件现在去哪只容器翻？",
			"墙角废铁桶里混进去的十斤紧固件是谁放的？",
		},
	},
	{
		slug:     "purity_seal_mark",
		question: "怎么辨认这批精铁矿的正规纯度凭证？",
		answer:   "这批精铁矿的纯度凭证盖着红泥三角印章，由矿场监工签名。",
		queries: [5]string{
			"这趟好矿的成色单据上盖的是啥颜色什么形状的印？",
			"正规检验票据归谁签字、看着有啥记号？",
			"带着三角红印的证明对应哪一桩手续？",
			"怎么查验矿石成色凭条是不是冒牌货？",
			"监工签完字的文件上有啥防伪印记？",
		},
	},
	{
		slug:     "forage_price_hike",
		question: "东市草料铺现在干草什么价钱？",
		answer:   "东市草料铺的燕麦捆涨价了，现在两枚铜币只能买三捆干草。",
		queries: [5]string{
			"眼下拿两枚铜板去喂牲口铺子能买几捆草？",
			"东边卖草料那家店的燕麦草现在啥行情？",
			"牲口吃的干草涨完价之后是怎么卖的？",
			"买三捆干草给骡子吃得掏几个铜子？",
			"东边那家草料铺最近价格变动咋样了？",
		},
	},
	{
		slug:     "quenching_water_source",
		question: "铁件淬火能用旁边的井水吗？",
		answer:   "铁匠铺旁边的井水含硫太重，淬火必须用南溪挑来的清水。",
		queries: [5]string{
			"旁边那口井打的水直接给铁件过水降温行不行？",
			"锻好车轴后必须去哪儿挑水来过水冷却？",
			"为什么门边井水不适合拿来给高强度铁件降温？",
			"打铁最后降温一道工序对水源有什么讲究？",
			"南溪挑回来的净水是留给哪道打铁环节用的？",
		},
	},
	{
		slug:     "missing_hubcap_milestone",
		question: "上回那辆运粮车在哪段路丢过轮毂盖？",
		answer:   "上个月修好的那辆运粮车在第十七号道标处丢过一只左轮毂盖。",
		queries: [5]string{
			"上回修完的那辆粮车在几号里程桩旁边掉过轮盖？",
			"第十七号道标附近曾经掉过什么车身小件？",
			"左轮中心罩盖是跑哪段路颠丢的？",
			"上个月出毛病修好的运粮车丢过啥配件？",
			"那只左轮毂盖到底是在哪处路标旁找不见的？",
		},
	},
	{
		slug:     "warranty_period_diff",
		question: "换新部件和旧件修整各自的保修期是多久？",
		answer:   "若选用快速更换新件修法，保修期管半年；旧件修整只保一个月。",
		queries: [5]string{
			"换全新零件和把老件敲打修补，售后分别管多久？",
			"哪种修法只肯给三十来天短保？",
			"能管大半年售后的对应哪种修理方案？",
			"快速换新件修完之后，质保期限能保多长？",
			"两套修车路子在保修时间上差在哪儿？",
		},
	},
	{
		slug:     "night_bell_ban",
		question: "石碑上对重车夜里过镇中心有什么禁令？",
		answer:   "村口石碑刻着古规：载重货车夜间过镇中心不得敲响铜铃。",
		queries: [5]string{
			"大车半夜穿镇子街心不准弄出什么声响？",
			"村口石碑上的老规矩专门禁了什么动静？",
			"天黑后进镇中心不能乱摇铃铛的是哪类车？",
			"半夜赶车过镇中心的祖传禁令具体是啥？",
			"石碑上写的夜间通行规矩跟车上铃铛啥关系？",
		},
	},
	{
		slug:     "notched_bronze_token",
		question: "盗匪头目留下的物证现在放哪了？",
		answer:   "盗匪头目曾留下一块缺角的青铜腰牌，现保存在治安官证物箱里。",
		queries: [5]string{
			"山贼头头丢下的那块残破牌子如今归谁锁着？",
			"抓那伙贼人时现场遗落的物证是什么材质的？",
			"治安官物证箱里面收着的那件随身牌子有啥缺损？",
			"缺了一个角的那块金属腰牌眼下放哪儿保存？",
			"官府物证箱里的那块残缺牌子是谁落下的？",
		},
	},
	{
		slug:     "ore_bag_weight",
		question: "罗德交代这批铁矿石每袋多重、一共几袋？",
		answer:   "铁矿主罗德交代，每袋矿石标准净重八十斤，总共十六袋。",
		queries: [5]string{
			"这趟要拉的好矿单包几斤、总共备了几袋？",
			"矿主那边清点出来的十六包矿石一包多沉？",
			"眼下这批精选矿料合计分成多少包等着装车？",
			"一包八十来斤的那批铁矿石总共凑了几份？",
			"矿主交代的这批矿石分量和打包数量是多少？",
		},
	},
	{
		slug:     "carpenter_closed_tomorrow",
		question: "城西木匠铺明天能买到榉木车辕吗？",
		answer:   "城西木匠铺明天休业去邻镇奔丧，买不到现货榉木车辕。",
		queries: [5]string{
			"西边做车架木活那家铺子明天开张不、有现货吗？",
			"为啥明儿个买不着修车用的硬木车把子？",
			"那家木匠店明天关门歇业是因为老板去邻镇办啥事？",
			"硬木车辕明天去城西边那家店能顺当买回来不？",
			"哪边的木工店明天不营业、害得现货断档？",
		},
	},
	{
		slug:     "landslide_penalty_waiver",
		question: "暴雨塌方耽误交货，契约里马丁会被扣违约金吗？",
		answer:   "运矿契约里写明：因暴雨塌方导致的延误不扣罚马丁的违约金。",
		queries: [5]string{
			"要是碰上大雨山路滑坡耽误交货，老板还得赔钱不？",
			"运货文书里头关于老天下雨封路免责是怎么定的？",
			"碰见哪种天灾延误交货时东家不会被扣罚钱？",
			"山体滑坡堵路造成的晚点算不算违约扣款？",
			"这趟文书里免除晚点罚金的具体情形是啥？",
		},
	},
	{
		slug:     "cart_repair_final_quote",
		question: "昨晚改完最终拍板的加急修车报价是多少、什么时候交车？",
		answer:   "罗兰最终拍板定案：失踪货车按换轴加急修，工钱五枚银币、耗时两刻钟，今晚戌时前交车。",
		queries: [5]string{
			"昨晚来回改完之后，最后拍板的那笔活儿一共几钱？",
			"敲定下来的那版修法承诺啥时辰能把车开走？",
			"这趟加急活儿最终定下的工费和修车用时分别是多少？",
			"推翻前面几轮草稿后，双方认下的正式修车条件怎么算？",
			"答应今晚天黑后交车的那笔定案，工钱和修法是什么？",
		},
	},
	{
		slug:     "smelter_coke_reserve",
		question: "前炉真正能用来锻打车轴的料还剩多少、旁边碎煤能用吗？",
		answer:   "前炉炼精铁只剩四斗上等焦炭，旁边的六筐碎煤只够烧水取暖，不能用来锻打车轴。",
		queries: [5]string{
			"真正能下炉打铁的那种好料眼下还余多少？",
			"炉边那堆用来烧热水的煤能不能拿去凑合修车轴？",
			"为什么旁边那几筐炭只能取暖烧水、不能进高炉？",
			"前头炉子炼精铁的顶用燃料如今还剩几斗？",
			"烧水用炭和锻打车轴的好炭怎么区分能不能用？",
		},
	},
	{
		slug:     "bridge_detour_weight",
		question: "满载八百斤矿车绕走西侧哪座桥能稳妥过河、要多花多久？",
		answer:   "若绕走西侧青石拱桥会多耗时半个时辰，但该桥限重一千二百斤，满载八百斤矿车也能稳妥通过。",
		queries: [5]string{
			"车装满后为了稳妥过河得绕走西边哪边、多耽搁多久？",
			"多花半个时辰绕过去的那座老石头桥承重上限是多少？",
			"能稳稳扛住满载矿车而不晃动的是西侧哪座桥？",
			"拉着八百斤货走西边绕路过桥安不安全？",
			"比起直接压坏窄木桥，改绕拱桥多耗多少时间？",
		},
	},
	{
		slug:     "payment_split_escrow",
		question: "马丁这笔修车款先垫多少、尾款等车拉到哪才结清？",
		answer:   "马丁同意先垫三枚银币采购铆钉和桐油，剩下两枚尾款等矿车拉回镇东货棚后再结清。",
		queries: [5]string{
			"买紧固件和防潮油那部分前期款先掏了多少？",
			"剩下的尾款要等矿车拉到哪个地界才结清？",
			"这笔修车费用东家是怎么拆成两段付账的？",
			"货车拖回东边棚子以后，还要再补结多少银钱？",
			"前面买料时先行垫出来的那笔账是多少？",
		},
	},
	{
		slug:     "apprentice_key_hook",
		question: "铁匠铺后门工具房的铁钥匙被阿林挂在哪儿了？",
		answer:   "学徒阿林把铁匠铺后门工具房的铁钥匙挂在了熔炉左侧铁钩上，别与旅店铜钥匙混淆。",
		queries: [5]string{
			"去后头放家伙那间屋拿东西，门匙挂哪儿了？",
			"炉子左手边钩子上吊着的是哪扇后门的钥匙？",
			"学徒提醒别和客栈那把混了的门匙到底塞哪了？",
			"开工具间找的是铁家伙还是铜家伙、挂炉子哪侧？",
			"后门那间小库房的门钥匙具体挂在熔炉哪一头？",
		},
	},
	{
		slug:     "ore_guard_shift",
		question: "卡伦交代今晚谁带队去接管受损货车现场、几点交班？",
		answer:   "卡伦队长交代：今晚子时由副手带两队巡逻队接管货车现场，平时城门换岗才走寅时。",
		queries: [5]string{
			"半夜去盯着那辆坏车的巡逻人马谁领头、啥时辰交手？",
			"副手带两队去照看货车和城门平日例行换岗时间差在哪？",
			"半夜子时安排过去接管货车现场的是哪路人？",
			"今晚坏车那边的夜班看守到底几点交班？",
			"护卫头领派往现场的夜间两队人马什么时候去接管？",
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
	// Multi-turn revision / cluster clutter inside (w, player, blacksmith) to test semantic ranking under near-identical history:
	{"第一轮试探修失踪货车时罗兰报的多少？", "修失踪货车第一轮试探报价：换整副大梁加急要六枚银币、明午交车，马丁嫌贵未定。"},
	{"第二轮改口只打铁皮补丁的方案作废了吗？", "修失踪货车第二轮方案：只打铁皮补丁不换轴，报价四枚银币两小时完工，因隐患大作废。"},
	{"第三轮说加急明天上午交车的版本后来怎么改了？", "修失踪货车第三轮草稿曾写五枚银币、明早卯时交车，随后马丁催着今晚用，只能重改。"},
	{"马丁第四轮压价到四枚半银币罗兰答应了吗？", "修失踪货车第四轮还价：马丁压到四枚半银币想今晚取车，罗兰算过工时耗材后直接拒绝。"},
	{"前天盘点后院煤仓时一共剩几筐炭？", "前天清晨盘点后院煤仓还有十五筐焦炭，昨天连续打了两副铁轮箍用掉了三筐。"},
	{"上个月前炉炼铁还剩几斗好焦炭？", "上个月月底盘前炉好焦炭还剩两斗半，前天刚从矿场补进六斗，昨晚又烧掉一批。"},
	{"昨天买进来的那七筐松木炭能进前炉炼铁吗？", "昨天拉回来的七筐松木炭火力太散，只能日常生火温茶，绝不能代替上等焦炭进前炉。"},
	{"学徒昨天误登记的炉前碎煤数量是多少？", "学徒昨天把四斗碎煤和六筐上等焦炭写反了，罗兰今早核账后当场划掉改过。"},
	{"南边木筏渡口现在能渡八百斤满载矿车吗？", "南边木筏枯水期只能载四百斤，八百斤满载矿车走南渡口一定会搁浅翻船。"},
	{"镇东那座石板渡口雨季货车能绕过去吗？", "镇东石板渡口水急石滑，虽然绕路少半个时辰，满载重车压上去极易侧翻。"},
	{"去年黑石桥大修前限重是多少斤？", "黑石桥前年大修前还能扛一千斤，这两年木板腐朽才掉到八百斤就响。"},
	{"青石拱桥南侧引道上个月是不是塌过边石？", "青石拱桥南侧引道上月修好边石后恢复通行，只是多绕半个时辰。"},
	{"马丁最初提的全额货到付款方案为什么被否决？", "马丁起初提出修好拉回货棚再一次性付清五枚银币，罗兰因无钱采买铆钉桐油直接拒绝。"},
	{"后来讨论先付一枚银币定金的折中方案成没成？", "第二轮付款协商中曾提议先付一枚银币定金买料、余下四枚到货结，但桐油不够仍未成。"},
	{"修车分期付款改口先垫两枚银币那版算不算数？", "昨晚马丁还问过先垫两枚银币买料、余款三枚货到镇东货棚结清，但罗兰核价后说差一枚。"},
	{"铁匠铺后院炭棚铁锁平时把钥匙挂哪儿？", "后院炭棚那把大铁锁平时没锁死，铁钥匙就挂在后院门框右侧钉子上。"},
	{"阿林前天把工具房铜钥匙放在工作台第几格？", "前天阿林曾把工具房备用的旧铜钥匙塞在工作台第二格抽屉，昨天已经收走换铁钥匙。"},
	{"熔炉右侧挂钩上吊着的那串钥匙是开哪儿的？", "熔炉右侧铁钩上挂着的是风箱保养油壶和料仓旧锁匙，不是工具房门钥匙。"},
	{"前晚卡伦临时把城门巡逻改到丑时是为什么？", "前晚因为西山狼群闹腾，卡伦临时将城门巡逻改到丑时，昨晚已经恢复寅时例行换岗。"},
	{"昨晚南门驿道是谁带队加派火把巡夜的？", "昨晚南门驿道由老兵张哥带一队人巡夜，配三支火把，没去货车出事那段。"},
	{"矿场监工安排谁白昼照看受损货车？", "矿场监工白天派了两个矿工照看受损货车，等天黑再由护卫队夜间人马接班。"},
	{"起初大伙猜货车是不是超载压裂大梁，后来排除了吗？", "起初检查货车时大伙怀疑是矿石超载压裂大梁，拆开底盘才确认大梁完好、只是左前轴磕裂。"},
	{"是不是左轮毂盖飞脱才导致前轴卡死的？", "检查过受损货车轮毂，两个轮毂盖都在，并非轮毂盖脱落卡死，是暗沟尖石磕裂左前轴。"},
	{"门前那口浅井水给两匹骡子饮用有事吗？", "铁匠铺门前浅井水虽然含硫重不能淬火，给骡马饮水洗车轮倒没大碍。"},
	{"快速换新部件和邻镇旧件修补的保修能混用吗？", "邻镇铁匠铺口头保修七天的规则只管他们那儿的清漆车轴，跟罗兰一个月/半年保修不同。"},
	// Extra competing cluster items for the newly colloquialized topics:
	{"雨季山路运盐袋用什么防潮遮盖？", "雨季走山道运盐袋只要盖一层油纸加草席，不必用双层浸蜡油布。"},
	{"货车上那块旧单层油布现在放哪了？", "货车原本配的那张单层破油布上个月在山路上刮烂了，早就扔进库房角落。"},
	{"新学徒昨天拉风箱一分钟拉了多少下？", "昨天学徒阿林拉风箱一分钟偷懒只拉了二十下，熔炉温度上不去只好返工。"},
	{"老周白昼走北岭林道还要带火把吗？", "白天走北岭林道光线足，护卫队只查带没带哨箭，不用点两支火把。"},
	{"商会在码头还租过别的货棚吗？", "商会月初曾短租过码头三号货棚两天，每天三枚铜币，上礼拜就退掉了。"},
	{"北墙角那只绿漆木桶里装了多少斤铁钉？", "北墙角标着杂铁的绿漆木桶里装着五斤旧铁钉，不是阿林上周放错的铆钉。"},
	{"矿场去年旧批生铁的检验单子盖什么章？", "矿场去年旧批生铁的凭条盖的是黑墨方印，由老会计签字，早不用了。"},
	{"西市粮店卖的干麦草现在几文钱？", "西市粮店卖的粗麦草一直两枚铜币五捆，没像东市燕麦捆那样涨价。"},
	{"镇南石牌坊上刻的禁令跟重车有关吗？", "镇南石牌坊刻的是集市摊位不得占道半尺，跟夜间重车过中心街敲铜铃没关系。"},
	{"盗匪头目随身带的另一件铜器在哪？", "盗匪随身那枚无缺口的铜铃铛早就充公挂在哨所了，没放进治安官证物箱。"},
	{"邻矿周老板前天送来的碎矿石有几袋？", "周老板前天送来的碎矿石每袋六十斤一共二十袋，已经拉去南坊炼炉。"},
	{"城西铁皮铺明天关门吗？", "城西铁皮铺明天照常开门卖铁皮，歇业奔丧的是旁边做木车辕的那家木匠铺。"},
	{"若是大雾迷路晚点交货还算免责吗？", "运矿契约里大雾迷路只宽限半个时辰，不像暴雨塌方那样直接免除违约金。"},
	{"货车原本车轮上的备用铁箍多大？", "货车备用的旧铁箍内径只有三尺八寸，套不进四尺二寸的标准车轮里。"},
	{"老车夫老周说另一匹黑骡子怎么了？", "老周说驿站那匹黑骡子前天闪了腰，得歇五天，这次拉矿只套那两匹栗色骡子。"},
	{"天黑前赶到东门市场交货运费能翻倍吗？", "加急翻倍只针对赶在日落前送到码头装船，送到东门集市按原价算。"},
	{"仓库门后挂着的铁环钥匙是开哪个箱子的？", "仓库门后挂着的铁环钥匙开的是装草料的木箱，跟旅店柜台后的备用铜钥匙不同。"},
	{"西门哨所上周还有一辆空木车经过吗？", "西门哨所上周三记录过一辆空木车天黑前往东城去了，没经过磨坊岔路。"},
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
	recallAt1Hits := 0
	recallAt3Hits := 0
	recallAt5Hits := 0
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
					if idxRank == 0 {
						recallAt1Hits++
					}
					if idxRank < 3 {
						recallAt3Hits++
					} else {
						t.Logf("MISS_TOP3 slug=%s rank=%d query=%q want=%d", topic.slug, idxRank+1, q, wantID)
					}
					if idxRank < 5 {
						recallAt5Hits++
					} else {
						t.Logf("MISS_TOP5 slug=%s rank=%d query=%q want=%d", topic.slug, idxRank+1, q, wantID)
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
		"seq_queries=%d recall_at_1=%d/%d(%.1f%%) recall_at_3=%d/%d(%.1f%%) recall_at_5=%d/%d(%.1f%%) recall_at_6=%d/%d(%.1f%%) scope_leaks=%d injected_leak_blocked=%d/60 "+
		"e2e_seq_p50_ms=%.2f e2e_seq_p95_ms=%.2f embed_p50_ms=%.2f embed_p95_ms=%.2f qdrant_p50_ms=%.2f qdrant_p95_ms=%.2f recheck_p50_ms=%.2f recheck_p95_ms=%.2f "+
		"concurrent_queries=%d concurrent_recall6=%d/%d e2e_concurrent_p50_ms=%.2f e2e_concurrent_p95_ms=%.2f "+
		"qdrant_err_fallback_n=%d qdrant_err_fallback_p50_ms=%.2f qdrant_err_fallback_p95_ms=%.2f "+
		"sqlite_recent_n=%d sqlite_recent_p50_ms=%.2f sqlite_recent_p95_ms=%.2f "+
		"timeout_cutoff_n=%d timeout_cutoff_p50_ms=%.2f timeout_cutoff_p95_ms=%.2f",
		totalMemories, projMs, bulkIndexSec, outboxDeferred, 16-outboxRemaining,
		seqQueries, recallAt1Hits, seqQueries, float64(recallAt1Hits)*100/float64(seqQueries),
		recallAt3Hits, seqQueries, float64(recallAt3Hits)*100/float64(seqQueries),
		recallAt5Hits, seqQueries, float64(recallAt5Hits)*100/float64(seqQueries),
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
