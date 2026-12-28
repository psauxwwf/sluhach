package models

import (
	"fmt"
	"strings"
)

// catalogModels returns the TinyASR model catalog. Sizes are compressed
// .tzf.gz download sizes; the manager stores decompressed .tzf files.
func catalogModels() []Model {
	return []Model{
		newModel("am", 36730123),
		newModel("ar", 31288180),
		newModel("be", 36771925),
		newModel("bg-sr-hr-bs-sl-mk", 36792910),
		newModel("bn", 35834382),
		newModel("el", 35845004),
		newModel("en-es-it-pt", 32201841),
		newModel("en-fa", 30111631),
		newModel("en-km", 30127841),
		newModel("en-ru-uk", 33400935),
		newModel("fa", 35815690),
		newModel("fr-de", 32274593),
		newModel("gu-bn-pa-si-or-as", 38290793),
		newModel("he", 37799563),
		newModel("hi-mr-ur", 31845582),
		newModel("hu-fi-et", 37774766),
		newModel("id-ms", 31307736),
		newModel("ja", 38764152),
		newModel("ka-hy", 36813389),
		newModel("kk-ky", 37766858),
		newModel("ko", 37771646),
		newModel("ku", 36787158),
		newModel("lt-lv", 36807639),
		newModel("mn", 36715471),
		newModel("my", 35838550),
		newModel("nl-sv-no-da-is-af", 38278216),
		newModel("pl-cs-sk", 31813763),
		newModel("ro-sq", 36809390),
		newModel("ta-te-kn-ml", 38749394),
		newModel("tg", 36742394),
		newModel("th-lo", 36804870),
		newModel("tk", 36778359),
		newModel("tr-az", 31313496),
		newModel("tt-ba", 37754681),
		newModel("uz", 34192838),
		newModel("vi", 36794068),
		newModel("yue", 39728127),
		newModel("zh", 37248428),
	}
}

func newModel(name string, sizeBytes int64) Model {
	size := fmt.Sprintf("%.1f", float64(sizeBytes)/(1024*1024))
	size = strings.TrimSuffix(strings.TrimSuffix(size, "0"), ".")
	return Model{
		Name:      name,
		Languages: strings.Split(name, "-"),
		SizeBytes: sizeBytes,
		Size:      size + " MiB",
	}
}
