package source

func choice(key, label, kind, defaultValue string, options ...PrefOption) PrefField {
	return PrefField{Key: key, Label: label, Kind: kind, Default: defaultValue, Options: options}
}

func mirrors(key, label string, urls ...string) PrefField {
	options := make([]PrefOption, 0, len(urls))
	for _, u := range urls {
		options = append(options, PrefOption{u, u})
	}
	return choice(key, label, "select_or_custom", urls[0], options...)
}

func localizedPrefs(d Descriptor) []PrefField {
	fields := d.PrefSchema()
	if !d.Configurable {
		return fields
	}
	mir := func(label string, urls ...string) { fields[0] = mirrors("mirror", label, urls...) }
	switch d.ID() {
	case "6492346234228542735":
		mir("API 镜像", "https://api.noymanga.com", "https://api.noyteam.online", "https://api.noy.asia")
	case "5768337869316468367":
		mir("API 镜像", picaCanonical)
		fields = append(fields, choice("quality", "图片画质", "select", "original", PrefOption{"original", "原图"}, PrefOption{"high", "高"}, PrefOption{"medium", "中"}, PrefOption{"low", "低"}))
	case "6286738698187452081":
		mir("网页镜像", "https://jmcomic-zzz.org", "https://jmcomic-zzz.one", "https://18comic.vip", "https://18comic.ink")
	case "6696312508930833206":
		mir("API 镜像", "https://api.manga2025.com", "https://api.mangacopy.com", "https://mapi.copy20.com", "https://api.2026copy.com", "https://api.copy4000.com")
	case "7057750772596492765":
		mir("网页镜像", "https://www.manhuagui.com", "https://tw.manhuagui.com", "https://www.mhgui.com")
		fields = append(fields, choice("restricted_chapters", "受限章节", "select", "false", PrefOption{"false", "隐藏"}, PrefOption{"true", "显示"}))
	case "4654438345013653772":
		mir("网页镜像", "https://tw.webmota.com", "https://www.kukuc.co", "https://www.twbzmg.com", "https://tw.baozimh.com")
		fields = append(fields, PrefField{Key: "image_origin", Label: "自定义图床地址", Kind: "url"})
	case "1506592945012434101":
		mir("API 镜像", "https://manwauu.cc", "https://manwari.cc", "https://manwaan.cc", "https://manwaye.cc", "https://manware.cc", "https://manwaqi.cc", "https://manwana.cc")
	case "3001986353":
		fields = fields[1:]
	case "7289707411592168382":
		mir("网页镜像", "https://www.bilimanga.net")
	}
	return fields
}
