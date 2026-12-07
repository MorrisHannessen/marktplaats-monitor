package i18n

// Texts of internal/deals: the warnings and extras of a listing on the deal
// list and in alerts, and the price checker's ranges and notes.
var _ = register(map[string][2]string{
	// Why a listing isn't a deal, or what to check.
	"deals.warning.no_fixed_price":     {"Geen bruikbare vaste vraagprijs", "No usable fixed asking price"},
	"deals.warning.reserved":           {"Gereserveerd, dus niet meer te koop", "Reserved — not an available deal"},
	"deals.warning.wanted":             {"Zoekertje of inkoopadvertentie", "Wanted or buying advert"},
	"deals.warning.damage":             {"Kapot, voor reparatie, ongetest of een geblokkeerde console", "Damage, repair, untested or blocked-console wording"},
	"deals.warning.price_kind":         {"De prijs is misschien een bod, maandbedrag, huur of vanafprijs", "Price may be a bid, instalment, rental or starting price"},
	"deals.warning.account":            {"Account of digitale bibliotheek: de inhoud is niet gewaardeerd", "Account or digital-library offer — contents not valued"},
	"deals.warning.placeholder_price":  {"€%d of minder voor een console: check of de prijs echt is en of alles erbij zit", "€%d or less for a console — check for a placeholder or missing hardware"},
	"deals.warning.version_missing":    {"Gevraagde versie (%s) staat niet in de titel", "Requested %s version is not confirmed in the title"},
	"deals.warning.xbox_missing":       {"Gevraagde Xbox Series-versie is niet bevestigd", "Requested Xbox Series version is not confirmed"},
	"deals.warning.switch2_missing":    {"Gevraagde Switch 2 is niet bevestigd", "Requested Switch 2 is not confirmed"},
	"deals.warning.version_unknown":    {"Versie niet genoemd; check bij de verkoper", "Version not stated; verify with the seller"},
	"deals.warning.edition_unknown":    {"Disc of digital niet genoemd", "Disc/digital edition not stated"},
	"deals.warning.not_console":        {"Modellen automatisch vergelijken kan alleen bij consoles die we kennen", "Automatic model comparison is available for supported consoles only"},
	"deals.warning.no_controller":      {"Geen controller erbij; reken de kosten mee", "No controller included; allow for its cost"},
	"deals.warning.promoted":           {"Gepromote advertentie; telt niet mee in prijsvergelijkingen", "Promoted listing; excluded from price comparisons"},
	"deals.warning.far_below":          {"Minder dan %d%% van vergelijkbare vraagprijzen: check hem goed voor je het een deal noemt", "Less than %d%% of comparable asking prices — verify before treating as a deal"},
	"deals.warning.console_not_main":   {"Gevraagde console is niet het hoofdproduct in de titel", "Requested console is not the main item in the title"},
	"deals.warning.product_not_main":   {"Gevraagd product staat niet als hoofdproduct in de titel", "Requested product is not confirmed as the main item in the title"},
	"deals.warning.compatibility_only": {"Product alleen genoemd als iets waar een accessoire op past", "Product mentioned only as accessory compatibility"},
	"deals.warning.related_main":       {"Een accessoire, game, onderdeel of doos is het hoofdproduct, niet wat je zoekt", "Related accessory, game, part or packaging is the main item, not the requested product"},
	"deals.warning.related_only":       {"De beschrijving biedt alleen een accessoire, game, onderdeel of doos aan", "Description offers only a related accessory, game, part or packaging"},
	"deals.warning.game_or_accessory":  {"De consolenaam kan een game of accessoire zijn; uit de titel blijkt niet dat het de console is", "Console name may identify a game or accessory; hardware is not clear in the title"},
	"deals.warning.not_included":       {"Gevraagd product zit er uitdrukkelijk niet bij", "Requested product is explicitly not included"},

	// What the seller mentions. Dutch drops "mentioned": the app and the alert
	// put "Verkoper noemt:" in front.
	"deals.extra.count":         {"%d %s", "%d %s mentioned"},
	"deals.extra.item":          {"%s", "%s mentioned"},
	"deals.extra.bundle":        {"extra's in de bundel, aantal niet genoemd", "Bundle contents mentioned; quantity unconfirmed"},
	"deals.extra.no_controller": {"geen controller", "No controller included"},

	// The price checker.
	"pricecheck.common":                {"Gangbare vraagprijzen", "Common asking prices"},
	"pricecheck.lowball":               {"Bod", "Lowball"},
	"pricecheck.lowball.explanation":   {"%d–%d%% van de mediaan. Een scherp eerste bod; reken op nee of een tegenbod.", "%d–%d%% of the median. An ambitious opening offer; expect rejection or a counteroffer."},
	"pricecheck.good_deal":             {"Goede deal", "Good deal"},
	"pricecheck.good_deal.explanation": {"%d–%d%% van de mediaan. Korting, met ruimte om te onderhandelen.", "%d–%d%% of the median. A discounted offer with room to negotiate."},
	"pricecheck.fair":                  {"Eerlijke prijs", "Fair price"},
	"pricecheck.fair.explanation":      {"%d–%d%% van de mediaan. Dicht bij wat anderen vragen.", "%d–%d%% of the median. Close to typical asking prices in this sample."},
	"pricecheck.group.unknown":         {"Versie onbekend", "Version unknown"},
	"pricecheck.extra.bundle":          {"met extra's", "with extras"},
	"pricecheck.extra.no_controller":   {"geen controller", "no controller"},
	// No longer given; price checks stored before the version groups (kept a
	// day) still carry it.
	"pricecheck.note.console_version": {"Noem de versie en uitvoering van de console, dan vergelijken we prijzen.", "Specify the console version and edition to get comparable prices."},
	"pricecheck.note.too_few":         {"We hebben minstens %d passende advertenties nodig. Probeer een gangbare modelnaam, of check later opnieuw.", "At least %d matching listings are needed. Try a more common model name, or check again later."},
})
