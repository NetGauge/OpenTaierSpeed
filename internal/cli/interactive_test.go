package cli

import (
	"reflect"
	"testing"

	"taierspeedtest/internal/engine"
)

func TestParseNums(t *testing.T) {
	got, err := parseNums("1,3,5-8", 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{1, 3, 5, 6, 7, 8}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if _, err := parseNums("0", 10); err == nil {
		t.Fatal("0 应被判为无效")
	}
	if _, err := parseNums("9-11", 10); err == nil {
		t.Fatal("超出范围应报错")
	}
	if _, err := parseNums("5-3", 10); err == nil {
		t.Fatal("倒序范围应报错")
	}
	got2, _ := parseNums("2 4、6；8", 10)
	if len(got2) != 4 {
		t.Fatalf("空格/顿号/分号分隔解析失败: %v", got2)
	}
}

func TestBSGKeys(t *testing.T) {
	keys := bsgKeys()
	if len(keys) != 9 {
		t.Fatalf("北上广三网应为 3 城 × 3 运营商 = 9，实际 %d", len(keys))
	}
	want := map[string]bool{
		"北京|北京|电信": true, "北京|北京|联通": true, "北京|北京|移动": true,
		"上海|上海|电信": true, "广东|广州|移动": true,
	}
	for k := range want {
		found := false
		for _, got := range keys {
			if got == k {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺少键 %s", k)
		}
	}
}

func TestExpandKeys(t *testing.T) {
	got := expandKeys([]string{"北京|北京", "上海|上海"}, []string{"电信", "联通"})
	want := []string{"北京|北京|电信", "北京|北京|联通", "上海|上海|电信", "上海|上海|联通"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestCityHelpers(t *testing.T) {
	cases := map[string]string{
		"红河哈尼族彝族自治州": "红河",
		"大理白族自治州":    "大理",
		"西双版纳傣族自治州":  "西双版纳",
		"海西蒙古族藏族自治州": "海西",
		"怒江傈僳族自治州":   "怒江",
		"玉树藏族自治州":    "玉树",
		"兴安盟":        "兴安",
		"北京市":        "北京",
	}
	for in, want := range cases {
		if got := engine.CityShort(in); got != want {
			t.Errorf("CityShort(%q)=%q want %q", in, got, want)
		}
	}
	if engine.CityTier("北京") != engine.TierCapital ||
		engine.CityTier("上海") != engine.TierMunicipal ||
		engine.CityTier("石家庄") != engine.TierProvincial ||
		engine.CityTier("包头") != engine.TierOther {
		t.Fatalf("行政级别权重错误: %d %d %d %d",
			engine.CityTier("北京"), engine.CityTier("上海"),
			engine.CityTier("石家庄"), engine.CityTier("包头"))
	}
	if r, _ := engine.RegionOf("北京"); r != "华北" {
		t.Fatalf("地区映射错误: %s", r)
	}
	if r, _ := engine.RegionOf("广东"); r != "华南" {
		t.Fatalf("地区映射错误: %s", r)
	}
}
