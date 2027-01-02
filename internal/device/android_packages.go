package device

// Restrict package updates and recovery to known clients, independently of
// user-provided resource overlays and launcher paths.
var androidGames = map[string]string{
	"Official": "com.hypergryph.arknights",
	"Bilibili": "com.hypergryph.arknights.bilibili",
	"YoStarEN": "com.YoStarEN.Arknights",
	"YoStarJP": "com.YoStarJP.Arknights",
	"YoStarKR": "com.YoStarKR.Arknights",
	"txwy":     "tw.txwy.and.arknights",
}

func AVDGameClient(pkg string) string {
	for client, name := range androidGames {
		if pkg == name {
			return client
		}
	}
	return ""
}
