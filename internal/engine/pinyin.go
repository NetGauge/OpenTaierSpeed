package engine

import (
	"strings"

	gopinyin "github.com/mozillazg/go-pinyin"
)

// 城市行政级别权重：首都 < 直辖市 < 省会/首府 < 其他
const (
	TierCapital    = 0 // 首都（北京）
	TierMunicipal  = 1 // 直辖市（上海/天津/重庆）
	TierProvincial = 2 // 省会 / 首府 / 特别行政区
	TierOther      = 3 // 其他地级市
)

// 常见民族名，用于精简“XX族自治州”
var ethnicNames = []string{
	"傈僳", "哈尼", "蒙古", "朝鲜", "土家", "布依", "纳西", "景颇", "阿昌", "普米",
	"德昂", "独龙", "基诺", "拉祜", "仡佬", "毛南", "仫佬", "撒拉", "东乡", "保安",
	"裕固", "锡伯", "哈萨克", "柯尔克孜", "塔吉克", "乌孜别克", "俄罗斯", "达斡尔",
	"鄂温克", "鄂伦春", "赫哲", "门巴", "珞巴", "维吾尔", "白", "傣", "彝", "藏",
	"回", "壮", "苗", "侗", "瑶", "满", "怒", "佤", "布朗", "水", "京", "畲", "黎",
	"羌", "土",
}

// CityShort 精简城市名：红河哈尼族彝族自治州 → 红河；西双版纳傣族自治州 → 西双版纳
func CityShort(name string) string {
	s := strings.TrimSpace(name)
	if strings.HasSuffix(s, "自治州") {
		base := strings.TrimSuffix(s, "自治州")
		for {
			trimmed := ""
			for _, e := range ethnicNames {
				if strings.HasSuffix(base, e+"族") {
					trimmed = strings.TrimSuffix(base, e+"族")
					break
				}
			}
			if trimmed == "" || len([]rune(trimmed)) < 2 {
				break
			}
			base = trimmed
		}
		if base != "" {
			return base
		}
	}
	for _, suf := range []string{"特别行政区", "自治州", "自治县", "地区", "盟", "市"} {
		s = strings.TrimSuffix(s, suf)
	}
	if s == "" {
		return strings.TrimSpace(name)
	}
	return s
}

// CityPinyin 返回城市名的全拼（小写、无声调），用于同一权重内的排序。
// 多音字按地名习惯修正；未知字符返回 "zz" 前缀保证排在中文之后。
func CityPinyin(name string) string {
	short := CityShort(name)
	if v, ok := namePinyinOverride[short]; ok {
		return v
	}
	var b strings.Builder
	for _, r := range short {
		if py, ok := pinyinChars[r]; ok {
			b.WriteString(py)
			continue
		}
		if py := gopinyin.Pinyin(string(r), gopinyin.NewArgs()); len(py) > 0 && len(py[0]) > 0 {
			b.WriteString(py[0][0])
			continue
		}
		b.WriteString("zz")
	}
	return b.String()
}

// 首都与直辖市
var municipalTier = map[string]int{
	"北京": TierCapital,
	"上海": TierMunicipal,
	"天津": TierMunicipal,
	"重庆": TierMunicipal,
}

// 省会 / 首府 / 特别行政区
var provincialCapitals = map[string]bool{
	"石家庄": true, "太原": true, "呼和浩特": true, "沈阳": true, "长春": true, "哈尔滨": true,
	"南京": true, "杭州": true, "合肥": true, "福州": true, "南昌": true, "济南": true,
	"郑州": true, "武汉": true, "长沙": true, "广州": true, "南宁": true, "海口": true,
	"成都": true, "贵阳": true, "昆明": true, "拉萨": true, "西安": true, "兰州": true,
	"西宁": true, "银川": true, "乌鲁木齐": true, "台北": true, "香港": true, "澳门": true,
}

// CityTier 返回城市行政级别权重
func CityTier(name string) int {
	short := CityShort(name)
	if t, ok := municipalTier[short]; ok {
		return t
	}
	if provincialCapitals[short] {
		return TierProvincial
	}
	return TierOther
}

// 大区顺序
var regionOrder = []string{"华北", "东北", "华东", "华中", "华南", "西南", "西北", "其他"}

var provinceRegion = map[string]string{
	"北京": "华北", "天津": "华北", "河北": "华北", "山西": "华北", "内蒙古": "华北",
	"辽宁": "东北", "吉林": "东北", "黑龙江": "东北",
	"上海": "华东", "江苏": "华东", "浙江": "华东", "安徽": "华东", "福建": "华东",
	"江西": "华东", "山东": "华东",
	"河南": "华中", "湖北": "华中", "湖南": "华中",
	"广东": "华南", "广西": "华南", "海南": "华南", "香港": "华南", "澳门": "华南", "台湾": "华南",
	"重庆": "西南", "四川": "西南", "贵州": "西南", "云南": "西南", "西藏": "西南",
	"陕西": "西北", "甘肃": "西北", "青海": "西北", "宁夏": "西北", "新疆": "西北",
}

// RegionOf 返回省份所属大区及其顺序索引
func RegionOf(prov string) (string, int) {
	r, ok := provinceRegion[prov]
	if !ok {
		return "其他", len(regionOrder) - 1
	}
	for i, x := range regionOrder {
		if x == r {
			return r, i
		}
	}
	return r, len(regionOrder) - 1
}

// RegionOrder 返回大区展示顺序
func RegionOrder() []string {
	out := make([]string, len(regionOrder))
	copy(out, regionOrder)
	return out
}
