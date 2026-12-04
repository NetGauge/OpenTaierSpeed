package engine

import "testing"

func TestCityPinyin(t *testing.T) {
	cases := map[string]string{
		"长沙": "changsha",
		"长春": "changchun",
		"重庆": "chongqing",
		"厦门": "xiamen",
		"六安": "luan",
		"蚌埠": "bengbu",
		"成都": "chengdu",
		"南京": "nanjing",
		"南昌": "nanchang",
	}
	for in, want := range cases {
		if got := CityPinyin(in); got != want {
			t.Errorf("CityPinyin(%q)=%q want %q", in, got, want)
		}
	}
	// 首字拼音同为 nan 时，按后续拼音排：南昌(nanchang) < 南京(nanjing)
	if !(CityPinyin("南昌") < CityPinyin("南京")) {
		t.Fatal("同首字拼音应按后续拼音排序")
	}
	// 东北三省会：长春(chang) < 哈尔滨(ha) < 沈阳(shen)
	if !(CityPinyin("长春") < CityPinyin("哈尔滨") && CityPinyin("哈尔滨") < CityPinyin("沈阳")) {
		t.Fatal("省会拼音排序错误")
	}
}

func TestCityTier(t *testing.T) {
	if CityTier("北京") != TierCapital {
		t.Fatal("北京应为首都权重")
	}
	for _, c := range []string{"上海", "天津", "重庆"} {
		if CityTier(c) != TierMunicipal {
			t.Fatalf("%s 应为直辖市权重", c)
		}
	}
	if CityTier("石家庄") != TierProvincial || CityTier("呼和浩特") != TierProvincial {
		t.Fatal("省会权重错误")
	}
	if CityTier("包头") != TierOther {
		t.Fatal("普通地级市权重错误")
	}
}

func TestRegionOf(t *testing.T) {
	cases := map[string]string{"北京": "华北", "辽宁": "东北", "上海": "华东", "湖北": "华中", "广东": "华南", "四川": "西南", "新疆": "西北"}
	for prov, want := range cases {
		if got, _ := RegionOf(prov); got != want {
			t.Errorf("RegionOf(%q)=%q want %q", prov, got, want)
		}
	}
}
