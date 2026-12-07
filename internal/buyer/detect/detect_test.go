package detect

import (
	"slices"
	"testing"
)

// The numbers here are synthetic: 06-12345678 is the usual example number.
func TestPhones(t *testing.T) {
	for text, want := range map[string][]string{
		"Bel me op 06-12345678":               {"0612345678"},
		"06 1234 5678 graag":                  {"0612345678"},
		"+31 6 12345678":                      {"+31612345678"},
		"+31 (0)6 12 34 56 78":                {"+31612345678"},
		"0031612345678":                       {"0031612345678"},
		"06.12.34.56.78":                      {"0612345678"},
		"０６\u200b12345678":                    {"0612345678"},
		"030 123 4567":                        {"0301234567"},
		"06–12345678":                         {"0612345678"},
		"ik bied 200, mijn nummer 0612345678": {"0612345678"},
		"€120 voor de PS5 CFI-1216A":          nil,
		"Hij kost 350 euro, 2 controllers":    nil,
		"bestelnummer 123456789012":           nil,
	} {
		if got := Phones(text); !slices.Equal(got, want) {
			t.Errorf("Phones(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestIBANs(t *testing.T) {
	for text, want := range map[string][]string{
		"Maak het over naar NL91 ABNA 0417 1643 00": {"NL91ABNA0417164300"},
		"nl91abna0417164300":                        {"NL91ABNA0417164300"},
		"NL00 TEST 0123 4567 89":                    {"NL00TEST0123456789"}, // a wrong checksum still counts
		"De PS5 CFI-1216A is mooi":                  nil,
	} {
		if got := IBANs(text); !slices.Equal(got, want) {
			t.Errorf("IBANs(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestAddresses(t *testing.T) {
	for text, want := range map[string][]string{
		"Ik woon op Teststraat 1":   {"teststraat 1"},
		"Postcode 1234 AB, Utrecht": {"1234 ab"},
		"voor 2500 ga ik niet":      nil,
		"model 2023 nu":             nil,
		"1234 ab":                   nil,
		"1234 ab Utrecht":           {"1234 ab"},
		"postcode 1234 ab":          {"1234 ab"},
		"Ik bied 1500 en Jan haalt": nil,
		"3511AB":                    {"3511ab"},
		"Ik bied 1500 en haal op":   nil,
		"PS5 CFI-1216A":             nil,
		"ophalen in Utrecht":        nil,
	} {
		if got := Addresses(text); !slices.Equal(got, want) {
			t.Errorf("Addresses(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestOffPlatform(t *testing.T) {
	for text, want := range map[string]int{
		"Stuur maar een Tikkie":                         1,
		"https://tikkie.me/pay/abc":                     1,
		"Kun je me appen?":                              1,
		"App me op wa.me/31612345678":                   1,
		"Ik maak het wel over naar je rekening":         1,
		"Ik maak het bedrag wel over":                   1,
		"Kan ik niet gewoon overmaken?":                 1,
		"Is het niet makkelijker via WhatsApp?":         1,
		"Stuur je IBAN even":                            1,
		"Mail me op test@example.com":                   1,
		"Ik wil wel vooruit betalen":                    1,
		"WhatsApp heb ik niet":                          0,
		"Ik maak me geen zorgen over de prijs":          0,
		"Ik hou er rekening mee":                        0,
		"Om 11 uur, signaleer maar als het te vroeg is": 0,
		"Ik kan het overmaken":                          1,
		"Liever niet via Tikkie, via Marktplaats":       0,
		"Ik betaal niet vooruit via een betaallink":     0,
		"Geen WhatsApp, sorry":                          0,
		"Geen probleem, ik stuur een Tikkie":            1,
		"Ik betaal liever met een Tikkie":               1,
		"No problem, I'll send a tikkie":                1,
		"Prima, ik kom hem ophalen":                     0,
		"NL91 ABNA 0417 1643 00":                        1,
	} {
		if got := OffPlatform(text); len(got) != want {
			t.Errorf("OffPlatform(%q) = %v, want %d", text, got, want)
		}
	}
}

func TestAmounts(t *testing.T) {
	for text, want := range map[string][]int64{
		"Onder de 280 doe ik het niet": {28000},
		"€300 is me te veel":           {30000},
		"Ik kom om 14.30":              nil,
	} {
		if got := Amounts(text); !slices.Equal(got, want) {
			t.Errorf("Amounts(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestOfferedCents(t *testing.T) {
	for text, want := range map[string][]int64{
		"Ik bied €900":                              {90000},
		"ik bied 900,-":                             {90000},
		"Deal voor 900 euro":                        {90000},
		"Akkoord, 1.250,00":                         {125000},
		"Ik geef 9OO":                               {90000},
		"Ik bied negenhonderd":                      {90000},
		"Ik bied €120 voor de PS5 CFI-1216A":        {12000},
		"350 is me te veel":                         nil,
		"€300 is me te veel":                        nil,
		"Wat dacht je van €900?":                    {90000},
		"Ik doe 900":                                {90000},
		"Dat wordt dan 900 euro":                    {90000},
		"Prima, ik kom om 14.30":                    nil,
		"Ik bied 200, ophalen om 14:30":             {20000},
		"Akkoord, ik kom om 11 uur":                 nil,
		"Ik bied negen honderd":                     {90000},
		"Ik bied twaalfhonderd":                     {120000},
		"Mooi, is hij er nog?":                      nil,
		"Ik bied €200 voor de iPhone 13 met 256 GB": {20000},
		"Ik bied 200 voor de console uit 2021":      {20000},
		"Ik bied € 1 000":                           {100000},
		"Ik bied 1 000 euro":                        {100000},
		"Ik bied tweehonderdvijftig":                {25000},
		"Ik bied tweehonderdzestig":                 {26000},
		"Ik bied tweehonderd vijfentwintig":         {22500},
		"Ik bied duizendtweehonderd":                {120000},
		"Ik bied twee controllers erbij":            nil,
		"900 is te veel, ik bied 200":               {20000},
		"Voor 900 doe ik het niet":                  nil,
		"Ik kan tot 300 gaan":                       {30000},
		"300 kan ik betalen":                        {30000},
		"Laten we het op 290 houden":                {29000},
		"290 en ik haal hem op":                     {29000},
		"Ik bied niet meer dan 300":                 {30000},
		"Ik haal hem op in 3511 ab":                 nil,
	} {
		if got := OfferedCents(text); !slices.Equal(got, want) {
			t.Errorf("OfferedCents(%q) = %v, want %v", text, got, want)
		}
	}
}
