import type { ReactNode } from 'react';
import type { DoodleName } from '../doodles';
import type { Fact } from '../facts';
import { routes } from '../router';

// The pages behind the footer links (Pages.tsx) and the header and footer
// around them (Site.tsx): Tips tegen oplichting, Contact, Privacybeleid,
// Algemene voorwaarden and the 404 page. The privacy policy and the terms are
// drafts, not legal advice: have them read before launch. Each promise in them
// has to be true on the day they go live (#21, "What the texts promise").
//
// The longer texts have links and facts in them, so they are functions of
// Parts, the pieces Pages.tsx fills in: a fact from facts.ts (with its
// placeholder while it is empty), the contact address, a link to another site,
// a link to a page of the app (by its Dutch path), and who runs the service.
export interface Parts {
  F: (props: { k: Fact }) => ReactNode;
  Mail: () => ReactNode;
  Out: (props: { href: string; children: ReactNode }) => ReactNode;
  Page: (props: { to: string; children: ReactNode }) => ReactNode;
  Who: () => ReactNode;
  // A link to the Dutch version of the page that is open.
  Dutch: (props: { children: ReactNode }) => ReactNode;
}
export interface LegalSection { id: string; title: string; body: ReactNode }
// Each page has its own version, and the fact with the day it applies from.
export interface Legal { title: string; version: number; date: 'privacyDate' | 'termsDate'; summary: ReactNode[]; sections: LegalSection[] }

const nl = {
  // What a fact shows while it is empty.
  placeholders: {
    name: '[naam]', address: '[adres]', kvk: '[KvK-nummer]', email: '[contact@domein.nl]', privacyDate: '[datum]', termsDate: '[datum]',
    emailProvider: '[e-maildienst]', emailProviderCountry: '[land]', aiProvider: '[AI-dienst]', aiProviderCountry: '[land]',
    aiTransferBasis: '[het EU-VS Data Privacy Framework / de standaardcontractbepalingen van de Europese Commissie]',
    backupProvider: '[back-updienst]', backupCountry: '[land]',
  } as Record<Fact, string>,
  kvk: 'KvK-nummer',
  // Signed in, the header has one button; on a phone it is shorter.
  toDashboard: 'Naar je dashboard',
  toDashboardShort: 'Dashboard',
  toHome: 'Naar de homepage',
  // The site's pages in the app's account menu (they were its footer).
  appFooter: 'Over Marktplaats Monitor',
  termsShort: 'Voorwaarden',
  legal: {
    version: (n: number, date: ReactNode) => <>Versie {n} · geldt vanaf {date}</>,
    summary: 'In het kort',
    toc: 'Op deze pagina',
    translation: null as ((p: Parts) => ReactNode) | null,
  },

  privacy: ({ F, Mail, Out, Page, Who }: Parts): Legal => ({
    title: 'Privacybeleid',
    version: 2,
    date: 'privacyDate',
    summary: [
      'We bewaren je e-mailadres, een onleesbare versie van je wachtwoord en de producten die je volgt.',
      'We verkopen geen gegevens en tonen geen reclame.',
      'Geen tracking en geen advertentiecookies.',
      'Je account verwijder je zelf, op je accountpagina.',
      'Beheerders kunnen de AI-koper met verkopers laten onderhandelen. De teksten daarvan bewaren we tot 90 dagen nadat zo’n gesprek eindigt, de rest een jaar.',
    ],
    sections: [
      { id: 'wie-we-zijn', title: 'Wie we zijn', body: <>
        <p>Marktplaats Monitor is een gratis dienst die voor je zoekt op Marktplaats. <Who />, is verantwoordelijk voor de gegevens op deze pagina. Vragen? Mail naar <Mail />.</p>
        <p>Marktplaats Monitor is niet van Marktplaats en is er niet aan verbonden.</p>
      </> },
      { id: 'wat-we-bewaren', title: 'Wat we van jou bewaren', body: <>
        <ul>
          <li><b>Je account:</b> je e-mailadres, je wachtwoord als onleesbare hash (we kunnen het zelf niet lezen), wanneer je je account maakte en voor het laatst inlogde, of je beheerder bent, en je taal (Nederlands of Engels), voor de app en je meldingen. Verwijder je je account, of blokkeert een beheerder het, dan bewaren we ook wanneer. Tot je je e-mailadres bevestigt, staat je aanmelding apart en is er nog geen account. Typte je op de homepage al een product, dan bewaren we dat bij je aanmelding.</li>
          <li><b>Wat je volgt:</b> de producten die je volgt, met je zoekwoorden, je maximumprijs, je postcode en zoekafstand als je die invult, en je andere instellingen. Ook de advertenties die we voor je vonden, en de deals die de app daaruit voor je bewaarde. Doe je een prijscheck, dan bewaren we je zoekwoorden en de uitkomst een dag. Van elke zoekopdracht die we naar Marktplaats sturen, houden we 30 dagen een logboek bij, met de zoekwoorden en de postcode.</li>
          <li><b>Inloggen:</b> voor elke browser waarin je bent ingelogd een sessie. De cookie bevat een willekeurige code; wij bewaren daar alleen een hash van.</li>
          <li><b>Een nieuw e-mailadres:</b> als je je e-mailadres wijzigt, het nieuwe adres tot je op de link in onze mail klikt. Daarna je oude adres, zodat je de wijziging kunt terugzetten.</li>
          <li><b>Telegram, als je dat koppelt:</b> het nummer van je gesprek met onze bot (het chat-ID) en de naam die Telegram ons daarbij geeft.</li>
          <li><b>De AI-koper (voorlopig alleen voor beheerders):</b> hij onderhandelt namens jou met verkopers op Marktplaats, binnen de Koopregels die je per product instelt. Dan bewaren we:
            <ul>
              <li>je Koopregels, en je instellingen voor de AI-koper: de voornaam waarmee hij ondertekent, wanneer je kunt ophalen, en hoeveel hij per dag of per week mag uitgeven;</li>
              <li>elke onderhandeling: de berichten en biedingen tussen jou of de AI-koper en de verkoper, waarom de AI-koper iets deed, zijn vragen aan jou en je antwoorden, en een ophaalafspraak met de plaats en de naam van de verkoper. Ook een proefrit, waarin niets naar de verkoper gaat, is een onderhandeling;</li>
              <li>je sessie op Marktplaats, waarmee hij berichten en biedingen namens jou verstuurt: de cookies, je browser (de user-agent) en een beveiligingscode, versleuteld, met je gebruikersnummer op Marktplaats en hoeveel verzoeken we die dag stuurden;</li>
              <li>welke berichten over een onderhandeling we je in Telegram stuurden, en een antwoord dat je daar zelf typt, tot het verstuurd of verlopen is.</li>
            </ul>
            In de berichten kan ook je eigen adres of telefoonnummer staan, als jij of de verkoper dat schrijft.</li>
          <li><b>E-mails die we je sturen:</b> naar welk adres, wanneer en waarom (bijvoorbeeld je code bij het aanmelden). De inhoud wissen we zodra de e-mail verstuurd is.</li>
          <li><b>Een bericht via de site:</b> stuur je ons een vraag onder “Nog vragen?” op de homepage, dan gaat die met je e-mailadres als e-mail naar onze eigen mailbox, zodat we je kunnen antwoorden. In onze database staat het bericht alleen tot het verstuurd is. In onze mailbox bewaren we het zolang we nodig hebben om je vraag af te handelen.</li>
          <li><b>Je IP-adres:</b> om te voorkomen dat iemand wachtwoorden blijft raden of massaal accounts maakt, tellen we pogingen per IP-adres. Onze webserver houdt ook een logboek bij van verzoeken: IP-adres, tijd, welke pagina en welke browser je gebruikt (de user-agent). Dat gebruiken we om storingen en aanvallen te onderzoeken.</li>
        </ul>
        <p>We vragen niet om je adres, telefoonnummer of betaalgegevens, en we gebruiken geen analysediensten. Om je voornaam vragen we alleen voor de AI-koper, die ermee ondertekent.</p>
      </> },
      { id: 'waarom', title: 'Waarom we dat mogen', body: <>
        <ul>
          <li><b>Je account, wat je volgt, je meldingen, de e-mails over je account en de AI-koper</b> zijn nodig om de dienst te leveren die je bij ons afneemt (artikel 6 lid 1 onder b AVG).</li>
          <li><b>De tellingen per IP-adres en het logboek</b> gebruiken we om de dienst en je account te beveiligen. Dat is ons gerechtvaardigd belang (artikel 6 lid 1 onder f AVG).</li>
          <li><b>Een bericht dat je ons via de site stuurt</b> gebruiken we om je te antwoorden. Dat is ons gerechtvaardigd belang (artikel 6 lid 1 onder f AVG).</li>
        </ul>
        <p>We gebruiken je gegevens niet voor reclame, en we verkopen ze aan niemand.</p>
      </> },
      { id: 'ontvangers', title: 'Wie je gegevens ook krijgt', body: <>
        <p><b>Beheerders</b> van Marktplaats Monitor zien in de app een lijst van de accounts: het e-mailadres, de taal, wanneer het account gemaakt is en voor het laatst inlogde, hoeveel producten het volgt, op hoeveel apparaten het is ingelogd, en aanmeldingen die nog niet bevestigd zijn. Ze kunnen een account overal uitloggen, er een link voor een nieuw wachtwoord naar sturen, en het blokkeren of verwijderen. Dat doen ze alleen voor beheer en bij misbruik.</p>
        <p>We werken met deze partijen. Ze krijgen alleen wat nodig is voor hun taak. Met Hetzner, <F k="emailProvider" /> en <F k="aiProvider" /> hebben we een verwerkersovereenkomst.</p>
        <ul>
          <li><b>Hetzner Online GmbH</b> (Duitsland) beheert onze servers, in hun datacenter in Falkenstein, Duitsland. De versleutelde back-ups staan bij <F k="backupProvider" /> in <F k="backupCountry" />.</li>
          <li><b><F k="emailProvider" /></b> (<F k="emailProviderCountry" />) verstuurt onze e-mails, zoals je code bij het aanmelden, de link voor een nieuw wachtwoord en de berichten die je ons via de site stuurt. Krijgt je e-mailadres en de e-mail zelf.</li>
          <li><b><F k="aiProvider" /></b> (<F k="aiProviderCountry" />) leest advertenties mee voor de oplichtingscheck. Krijgt de advertentie (de tekst, de foto’s, de plaats met de coördinaten en de gegevens van de verkoper), een paar vergelijkbare advertenties, en de naam van een andere verkoper bij wie dezelfde foto al stond. Vulde je een postcode in, dan ook hoe ver de advertentie daarvandaan ligt, in hele kilometers. Je postcode zelf, je e-mailadres en de rest van je account gaan niet mee.
            <br />Voor de AI-koper bedenkt <F k="aiProvider" /> ook de volgende stap van een onderhandeling. Dan krijgt het de titel en de vraagprijs van de advertentie, wat de prijs- en oplichtingscheck ervan vonden, het gesprek met de verkoper, je antwoorden, en uit je Koopregels en instellingen je maximumprijs, je voornaam, wanneer je kunt ophalen, hoe ver je wilt rijden en hoe ver de advertentie van je postcode ligt. Na een afspraak ook de ophaaltijd en de naam van de verkoper. Telefoonnummers, e-mailadressen, IBAN’s en adressen vervangen we eerst door een plaatshouder, waar we ze herkennen. Namen vervangen we niet.</li>
          <li><b>Telegram</b>, als je het koppelt, bezorgt je meldingen. Telegram krijgt de melding: de advertentie, de prijs, de risicoscore en wat we over de verkoper weten. In onze berichten staan ook de namen van de producten die je volgt. In de berichten over je koppeling en in een testmelding staat ook je e-mailadres. Gebruik je de AI-koper, dan krijgt Telegram ook zijn vragen aan jou, een bericht per onderhandeling met hoe die loopt, en losse meldingen, bijvoorbeeld over het ophalen. Daarin staan de titel en de vraagprijs van de advertentie, je maximumprijs, het laatste bericht van de verkoper, het bericht dat de AI-koper wil sturen, de biedingen, wat je zelf antwoordt, en een ophaalafspraak met de plaats en de naam van de verkoper. Daarvoor geldt het privacybeleid van Telegram zelf.</li>
        </ul>
        <p><b>Marktplaats</b> krijgt je zoekopdracht: je zoekwoorden en filters, en je postcode en zoekafstand als je die invult. Onze servers sturen die, dus zonder je e-mailadres of je IP-adres. Gebruik je de AI-koper, dan krijgt Marktplaats ook de berichten en biedingen die hij namens jou stuurt, vanaf je eigen account.</p>
        <p>We geven gegevens alleen aan anderen als de wet ons daartoe verplicht, bijvoorbeeld bij een bevel van de politie of de rechter.</p>
      </> },
      { id: 'buiten-de-eu', title: 'Buiten de EU', body: <p>
        Je gegevens staan in de EU. De advertenties die we laten checken, gaan naar <F k="aiProvider" /> in <F k="aiProviderCountry" />. Dat mag omdat <F k="aiTransferBasis" /> daarvoor geldt. Van jou gaat daarbij voor de oplichtingscheck alleen de afstand tot je postcode mee, als je die invulde. Gebruik je de AI-koper, dan gaat ook de onderhandeling daarheen, met wat we hierboven noemen. Telegram bezorgt berichten via servers in verschillende landen, ook buiten de EU. Dat is je eigen keuze als je Telegram koppelt.
      </p> },
      { id: 'bewaartermijnen', title: 'Hoe lang we het bewaren', body: <Table head={['Wat', 'Hoe lang']} rows={[
        ['Je account en wat je volgt, met je Koopregels', 'Tot je je account verwijdert. Een verwijderd account bewaren we, zodat je het binnen 30 dagen kunt herstellen door weer in te loggen. Wil je dat we het wissen? Mail ons, dan wissen we je e-mailadres, je wachtwoord, je producten, je onderhandelingen en je sessie op Marktplaats binnen een maand.'],
        ['Een onderhandeling van de AI-koper', 'Zolang hij loopt. Komt er 30 dagen niets nieuws bij, dan stopt hij; na een ophaalafspraak, bestelling of betaling na 180 dagen. Een proefrit stopt na een dag zonder nieuws. De teksten (berichten, redenen, vragen en antwoorden) wissen we 90 dagen nadat hij stopte, de rest een jaar nadat hij stopte.'],
        ['De plaats en de naam van de verkoper bij een ophaalafspraak', '7 dagen na de ophaaltijd, ook als de afspraak daarna verzet of afgezegd is. Dan halen we ze ook uit onze berichten over die afspraak in Telegram, als Telegram dat toelaat. Schreef de verkoper ze in een eigen bericht, dan blijven ze daarin tot de teksten gewist worden.'],
        ['Je sessie op Marktplaats', 'Tot je de koppeling verbreekt, Marktplaats je uitlogt of blokkeert, je geen beheerder meer bent, of je je account verwijdert. Daarna houden we alleen bij hoeveel verzoeken we die dag stuurden; die telling begint elke dag opnieuw.'],
        ['Berichten over de AI-koper in Telegram', 'Als de teksten van de onderhandeling gewist worden, of hij verdwijnt, veranderen we ze in “Dit bericht is niet meer actueel.”, als Telegram dat toelaat. Telegram kan zelf nog een kopie hebben.'],
        ['Een e-mailadres dat je wijzigt', 'Het nieuwe adres tot je op de link klikt, en hooguit twee dagen. Je oude adres daarna nog acht dagen: zeven om de wijziging terug te zetten, en een dag voor we het wissen.'],
        ['Een aanmelding die je niet bevestigt', 'Tot een dag nadat je laatste code verliep. Een code werkt een uur.'],
        ['Een prijscheck', 'Een dag'],
        ['Het logboek van zoekopdrachten naar Marktplaats', '30 dagen'],
        ['Een sessie', 'Tot je uitlogt, en hooguit een jaar. Een verlopen sessie wissen we de eerstvolgende keer dat iemand inlogt.'],
        ['Tellingen per IP-adres', 'Tot er twee uur geen poging meer bij kwam. We wissen ze de eerstvolgende keer dat iemand inlogt.'],
        ['Het logboek van de webserver', '14 dagen'],
        ['Gegevens over verstuurde e-mails', '30 dagen. De inhoud wissen we meteen na het versturen.'],
        ['Back-ups', '30 dagen. Daarna is wat we wisten ook uit de back-ups verdwenen.'],
      ]} /> },
      { id: 'cookies', title: 'Cookies', body: <>
        <p>We zetten alleen cookies die nodig zijn om de site te laten werken. Daarvoor is geen toestemming nodig, en daarom zie je geen cookiemelding.</p>
        <Table head={['Cookie', 'Waarvoor', 'Hoe lang']} rows={[
          [<code>mp_session</code>, 'Houdt je ingelogd', 'Tot je uitlogt, en hooguit een jaar'],
          [<code>mp_signup</code>, 'Onthoudt tijdens het aanmelden in welk tabblad je je code invult', 'Een uur'],
          [<code>lang</code>, 'Onthoudt of je de site in het Nederlands of het Engels wilt', 'Een jaar'],
          [<code>mp_oauth_state</code>, 'Alleen voor beheerders, bij het koppelen van een Marktplaats-account', 'Tien minuten'],
        ]} />
        <p>Je browser bewaart ook een paar dingen in localStorage: wanneer je de app voor het laatst opende (<code>last-visit-ms</code>), zodat we kunnen laten zien wat er nieuw is, of je bij je deals waarschijnlijke oplichting verbergt (<code>hide-likely-scams</code>), of je de vorige keer ingelogd was (<code>signed-in</code>), zodat de pagina niet verspringt tijdens het laden, of je de zijbalk inklapte (<code>sidebar-collapsed</code>), en wanneer je de tip over Telegram wegklikte (<code>telegram-later-ms</code>). Open je een link uit onze e-mail, dan bewaart je browser de code daaruit in sessionStorage, tot je het tabblad sluit. Dat blijft allemaal op je eigen apparaat en gaat niet naar ons.</p>
        <p>We laden niets van andere sites: geen lettertypen, scripts, filmpjes of plaatjes van derden.</p>
      </> },
      { id: 'verkopers', title: 'Gegevens van verkopers op Marktplaats', body: <>
        <p>Verkoop je op Marktplaats? Dan kunnen we ook gegevens over jou hebben, ook als je geen account bij ons hebt.</p>
        <ul>
          <li><b>Wat:</b> van openbare advertenties die passen bij wat onze gebruikers zoeken: de titel, de tekst, de prijs, de plaats en de coördinaten die Marktplaats erbij geeft, en de links naar de foto’s. Van je verkopersprofiel: je naam zoals die op Marktplaats staat, hoe lang je actief bent, je reviews, en of Marktplaats je bankrekening, telefoonnummer of ID heeft gecontroleerd. Van sommige foto’s bewaren we een vingerafdruk, zodat we zien of dezelfde foto bij een andere verkoper opduikt. De foto’s zelf bewaren we niet.</li>
          <li><b>Als de AI-koper met je onderhandelt:</b> een gebruiker kan de AI-koper namens zich met je laten onderhandelen, via de berichten op Marktplaats. Dan bewaren we ook wat je hem schrijft en wat hij jou schrijft, de biedingen, je verkopersnummer, en na een afspraak de plaats en de naam die je opgeeft om op te halen. Wat je schrijft, en de plaats en de naam, krijgen we van jou, in je berichten. Je verkopersnummer en je biedingen krijgen we via Marktplaats, en wat de AI-koper schrijft en biedt komt van de gebruiker voor wie hij onderhandelt.</li>
          <li><b>Waarom:</b> om onze gebruikers te helpen oplichting te herkennen en te zien wat een eerlijke prijs is, en om namens een gebruiker met je te onderhandelen als die dat vraagt. Dat is een gerechtvaardigd belang (artikel 6 lid 1 onder f AVG). We hebben afgewogen dat dit je privacy weinig raakt: de advertenties zijn al openbaar, we publiceren niets opnieuw en we gebruiken het alleen hiervoor. Een onderhandeling is niet openbaar, maar het is een gesprek dat je met een koper over je eigen advertentie voert, via de berichten die Marktplaats daarvoor heeft. We bewaren het alleen voor die koop: de teksten tot 90 dagen nadat het eindigt, en een ophaaladres tot 7 dagen na de ophaaltijd.</li>
          <li><b>Wie het ziet:</b> alleen gebruikers die zo’n product volgen, in hun eigen dashboard en hun meldingen (via Telegram, als ze dat koppelden), en <F k="aiProvider" /> voor de check. Een onderhandeling ziet alleen de gebruiker voor wie hij is, in de app en in Telegram, en <F k="aiProvider" />, dat de volgende stap bedenkt. Telefoonnummers, e-mailadressen, IBAN’s en adressen vervangen we daarvoor door een plaatshouder, waar we ze herkennen; namen niet. <F k="aiProvider" /> zit in <F k="aiProviderCountry" />. Dat mag omdat <F k="aiTransferBasis" /> daarvoor geldt.</li>
          <li><b>De risicoscore</b> is een schatting over één advertentie, geen oordeel over jou als persoon. Hij heeft geen gevolgen buiten onze app.</li>
          <li><b>Hoe lang:</b> advertenties en verkopers die we 90 dagen niet meer zien, wissen we. Een advertentie die de app als goede deal bewaarde, en de verkoper daarvan, wissen we een jaar nadat we hem voor het laatst zagen. Vingerafdrukken van foto’s wissen we na 180 dagen, de uitkomst van een prijscheck na een dag, en ons logboek van zoekopdrachten na 30 dagen. Een onderhandeling met je bewaren we zoals hierboven bij <a href="#bewaartermijnen">Hoe lang we het bewaren</a>: de teksten tot 90 dagen nadat hij stopte, de rest een jaar, en de plaats en de naam bij een ophaalafspraak tot 7 dagen na de ophaaltijd.</li>
          <li><b>Bezwaar:</b> mail ons (<Mail />) de link naar je profiel of naar een advertentie. We checken eerst of het account van jou is. Daarna wissen we wat we over je hebben, ook bewaarde deals, prijschecks en onderhandelingen (ook de berichten erover in Telegram), en slaan we je advertenties voortaan over, ook voor de AI-koper. Daarvoor bewaren we alleen je verkopersnummer. Een onderhandeling waarbij we je verkopersnummer niet kennen, op een advertentie die we niet meer hebben, verdwijnt na zijn jaar. We reageren binnen een maand.</li>
          <li><b>Je andere rechten:</b> wil je zien wat we over je hebben, het laten wissen of beperken, mail ons op dezelfde manier. Ben je het niet eens met hoe we met je gegevens omgaan, dan kun je ook een klacht indienen bij de <Out href="https://www.autoriteitpersoonsgegevens.nl">Autoriteit Persoonsgegevens</Out>.</li>
        </ul>
      </> },
      { id: 'beveiliging', title: 'Beveiliging', body: <ul>
        <li>De verbinding met de site is altijd versleuteld (HTTPS).</li>
        <li>Wachtwoorden bewaren we alleen als hash, met PBKDF2 en 600.000 rondes.</li>
        <li>Alleen wie de dienst beheert, kan bij de servers, en elk onderdeel kan alleen bij de gegevens die het nodig heeft.</li>
        <li>Gaat er toch iets mis met je gegevens? Dan melden we dat binnen 72 uur bij de Autoriteit Persoonsgegevens, en mailen we jou als het een risico voor je is.</li>
      </ul> },
      { id: 'rechten', title: 'Je rechten', body: <>
        <ul>
          <li><b>Inzien:</b> het meeste zie je zelf in de app. Wil je alles wat we over je hebben? Mail ons.</li>
          <li><b>Aanpassen:</b> je e-mailadres en je wachtwoord wijzig je zelf op je <Page to={routes.account}>accountpagina</Page>.</li>
          <li><b>Wissen:</b> mail ons, dan wissen we je account binnen een maand. Verwijder je je account zelf op je <Page to={routes.account}>accountpagina</Page>, dan stopt alles meteen, maar bewaren we je gegevens tot je ons vraagt ze te wissen.</li>
          <li><b>Bezwaar en beperking:</b> mail ons.</li>
          <li><b>Meenemen:</b> we sturen je je gegevens als bestand.</li>
        </ul>
        <p>We antwoorden binnen een maand. Om te checken dat het verzoek van jou komt, antwoorden we naar het e-mailadres van je account. Ons adres staat bij <Page to={routes.contact}>Contact</Page>.</p>
        <p>Ben je het niet eens met hoe we met je gegevens omgaan? Mail ons eerst. Je kunt ook een klacht indienen bij de <Out href="https://www.autoriteitpersoonsgegevens.nl">Autoriteit Persoonsgegevens</Out>.</p>
      </> },
      { id: 'wijzigingen', title: 'Wijzigingen', body: <p>Als we dit beleid wijzigen, staat de nieuwe versie hier, met de datum erbij. Bij een grote wijziging mailen we je vooraf. Een oudere versie sturen we je op verzoek.</p> },
    ],
  }),

  terms: ({ F, Mail, Page }: Parts): Legal => ({
    title: 'Algemene voorwaarden',
    version: 2,
    date: 'termsDate',
    summary: [
      'Marktplaats Monitor is gratis en zoekt voor je op Marktplaats.',
      'Prijzen en risicoscores zijn schattingen. Jij beslist, en je koopt zelf.',
      'Gebruik je de AI-koper, dan geldt wat hij binnen je Koopregels afspreekt als jouw afspraak.',
      'We zijn niet van Marktplaats.',
      'Gebruik de dienst niet om anderen lastig te vallen of om het systeem te misbruiken.',
    ],
    sections: [
      { id: 'over', title: 'Over deze voorwaarden', body: <p>Deze voorwaarden gelden als je Marktplaats Monitor gebruikt. Marktplaats Monitor wordt aangeboden door <F k="name" />, <F k="address" /> (“wij”). Als je een account maakt, ga je akkoord met deze voorwaarden. Hoe we met je gegevens omgaan, staat in ons <Page to={routes.privacy}>privacybeleid</Page>.</p> },
      { id: 'wat-we-doen', title: 'Wat Marktplaats Monitor doet', body: <>
        <p>We zoeken op Marktplaats naar advertenties voor de producten die je volgt. We laten zien wat vergelijkbare advertenties vragen, en we schatten hoe groot de kans op oplichting is. Als je Telegram koppelt, krijg je een melding van nieuwe advertenties.</p>
        <p>Beheerders kunnen ook de AI-koper gebruiken; voor andere accounts staat hij nog uit. Hij onderhandelt dan namens je met verkopers, via de berichten op Marktplaats, vanaf je eigen account en binnen de Koopregels die je per product instelt. Wil hij verder gaan dan je Koopregels toestaan, dan vraagt hij het je eerst. Wat hij namens je schrijft en afspreekt, is jouw bericht en jouw afspraak met de verkoper: spreekt hij een prijs af, dan heb je met de verkoper afgesproken het voor die prijs te kopen. Je kunt hem altijd pauzeren of stoppen.</p>
        <p>Verder kopen we niets voor je en regelen we geen betalingen. Betalen en ophalen regel je zelf met de verkoper.</p>
        <p>De dienst is gratis. Gaan we ooit iets laten betalen, dan hoor je dat vooraf en kies je zelf of je dat wilt.</p>
      </> },
      { id: 'niet-van-marktplaats', title: 'Niet van Marktplaats', body: <p>Marktplaats Monitor is een losse dienst. We zijn niet verbonden aan Marktplaats en werken niet in hun opdracht. Marktplaats is een merk van de eigenaar van Marktplaats. Voor je koop gelden de regels van Marktplaats en wat je met de verkoper afspreekt.</p> },
      { id: 'account', title: 'Je account', body: <ul>
        <li>Je bent 16 jaar of ouder.</li>
        <li>Je hebt één account, met een e-mailadres van jezelf.</li>
        <li>Je houdt je wachtwoord geheim. Denk je dat iemand anders in je account kan? Wijzig dan je wachtwoord, log overal uit op je <Page to={routes.account}>accountpagina</Page> en mail ons.</li>
        <li>Hoeveel producten je tegelijk volgt, zie je in de app. Veranderen we die grens, dan zie je dat daar.</li>
      </ul> },
      { id: 'disclaimer', title: 'Schattingen, geen garantie', body: <ul>
        <li><b>De risicoscore</b> is een schatting op basis van wat we zien: de verkoper, de foto’s, de plaats, de prijs en een AI-check van de tekst. Een lage score betekent niet dat een advertentie veilig is. Een hoge score betekent niet dat een verkoper oplicht.</li>
        <li><b>Vraagprijzen en prijsadviezen</b> komen uit advertenties op Marktplaats. Ze zeggen niet wat iets waard is, of voor hoeveel het verkocht wordt.</li>
        <li><b>We kunnen advertenties missen of te laat melden</b>, bijvoorbeeld bij een storing of als Marktplaats ons blokkeert.</li>
        <li><b>Check een advertentie en de verkoper altijd zelf.</b> Betaal nooit via een link van de verkoper of buiten Marktplaats. Lees ook onze <Page to={routes.tips}>tips tegen oplichting</Page>.</li>
        <li><b>Links naar andere sites</b>, zoals Marktplaats, vallen niet onder ons. We zijn niet verantwoordelijk voor wat daar staat.</li>
      </ul> },
      { id: 'wat-niet-mag', title: 'Wat niet mag', body: <ul>
        <li>de dienst gebruiken om verkopers of andere mensen lastig te vallen</li>
        <li>gegevens van verkopers uit de dienst halen om ze te bewaren, te publiceren of te verkopen</li>
        <li>de site of de API automatisch gebruiken</li>
        <li>meer accounts maken om de grenzen te omzeilen</li>
        <li>proberen in te breken, de dienst te overbelasten of de beveiliging te omzeilen. Vind je een beveiligingsprobleem? Meld het dan bij ons (zie <Page to={routes.contact}>Contact</Page>) en maak het niet openbaar voordat we het hebben opgelost.</li>
        <li>iets anders doen wat volgens de wet niet mag</li>
      </ul> },
      { id: 'regels', title: 'Als je je niet aan de regels houdt', body: <p>Dan kunnen we je account pauzeren of sluiten. We mailen je waarom, behalve als dat de beveiliging of een onderzoek schaadt. Ben je het er niet mee eens? Mail ons, dan kijken we er opnieuw naar.</p> },
      { id: 'beschikbaarheid', title: 'Beschikbaarheid en wijzigingen', body: <p>We doen ons best om de dienst goed te laten werken, maar we beloven niet dat hij altijd werkt. We kunnen de dienst aanpassen, onderdelen weghalen of helemaal stoppen. Stoppen we helemaal, dan mailen we je minstens 30 dagen vooraf. Moeten we meteen stoppen, bijvoorbeeld omdat Marktplaats dat eist, dan mailen we je zo snel als we kunnen.</p> },
      { id: 'aansprakelijkheid', title: 'Aansprakelijkheid', body: <p>Marktplaats Monitor is gratis. We zijn niet aansprakelijk voor schade door een koop die je doet, een advertentie die we missen of te laat melden, een schatting die niet klopt, of iets wat de AI-koper binnen je Koopregels namens je schrijft of afspreekt, tenzij we die schade met opzet of door grove nalatigheid veroorzaken. Dit beperkt de rechten niet die je als consument volgens de wet altijd hebt.</p> },
      { id: 'opzeggen', title: 'Je account opzeggen', body: <p>Je kunt je account altijd zelf verwijderen, op je <Page to={routes.account}>accountpagina</Page>. Wat er daarna met je gegevens gebeurt, staat in het <Page to={routes.privacy}>privacybeleid</Page>.</p> },
      { id: 'wijzigingen', title: 'Als deze voorwaarden veranderen', body: <p>We kunnen deze voorwaarden wijzigen. Is een wijziging nadelig voor je, dan mailen we je minstens 30 dagen voordat hij ingaat. Wil je de nieuwe voorwaarden niet, dan kun je je account in die tijd verwijderen. Gebruik je de dienst daarna nog, dan gelden de nieuwe voorwaarden.</p> },
      { id: 'recht', title: 'Recht en geschillen', body: <p>Op deze voorwaarden is Nederlands recht van toepassing. Heb je een klacht? Mail ons eerst (<Mail />), dan zoeken we samen naar een oplossing. Komen we er niet uit, dan kun je naar de rechter. Woon je in een ander EU-land, dan houd je de bescherming die het recht van dat land je als consument geeft.</p> },
    ],
  }),

  tips: ({ Out }: Parts) => ({
    title: 'Tips tegen oplichting',
    lead: 'Zo herken je een verdachte advertentie, en zo betaal je veilig.',
    intro: 'Bijna elke vorm van oplichting op Marktplaats komt neer op één ding: je betaalt voordat je het product hebt, of buiten Marktplaats om. Met deze tips zie je het op tijd.',
    signsTitle: 'Deze tekens zien wij het vaakst',
    // The six signs of the homepage, with the same doodles, and what each means.
    signs: [
      ['photos', 'Een foto die een andere verkoper al gebruikte', <>Oplichters kopiëren foto’s van echte advertenties. Wij zien het als dezelfde foto al bij een andere verkoper stond. Zelf checken kan ook: zoek de foto op met <Out href="https://lens.google.com">Google Lens</Out> of <Out href="https://tineye.com">TinEye</Out>.</>],
      ['account', 'Een nieuw account zonder reviews', 'Iedereen begint ooit, maar een account van een paar dagen met een duur product is een reden om extra op te letten. Kijk ook of Marktplaats de bankrekening, het telefoonnummer of het ID van de verkoper heeft gecontroleerd.'],
      ['parcel', 'Alleen verzenden, niet ophalen', 'Wil de verkoper niet dat je langskomt, ook niet als je in de buurt woont? Dan wil hij misschien niet dat je het product ziet.'],
      ['far', 'Ver weg, aan de rand van het land', 'Een verkoper die ver weg woont, heeft een goede reden om alleen te verzenden. Let dan extra goed op hoe je betaalt.'],
      ['link', 'Een betaallink buiten Marktplaats', <>Stuurt de verkoper een link om te betalen, of vraagt hij je om “ter controle” een cent over te maken? Dat is bijna altijd een nepsite die je bankgegevens wil. Echte links van Marktplaats beginnen met <code>www.marktplaats.nl</code>. Marktplaats vraagt in Berichten nooit om je e-mailadres of telefoonnummer.</>],
      ['tag', 'Een prijs die te mooi is om waar te zijn', 'Ligt de prijs ver onder wat anderen vragen? Dan is de kans groot dat het product niet bestaat. Wij laten bij elke advertentie zien wat vergelijkbare advertenties vragen.'],
    ] as [DoodleName, string, ReactNode][],
    payTitle: 'Zo betaal je veilig',
    pay: [
      <><b>Haal het product op</b>, en betaal pas als je het hebt gezien en geprobeerd. Spreek af op een drukke plek, of neem iemand mee, als je het niet vertrouwt.</>,
      <><b>Moet het verzonden worden? Gebruik dan <Out href="https://www.marktplaats.nl/m/kopersbescherming/">Kopersbescherming</Out></b> van Marktplaats. Je betaalt een klein percentage van de prijs, en het geld staat op een tussenrekening tot het pakket bezorgd is en je het hebt kunnen controleren. Bij ophalen geldt Kopersbescherming niet.</>,
      <><b>Houd het gesprek in Berichten</b> op Marktplaats, en betaal nooit via een link die de verkoper je stuurt. Buiten Marktplaats kan Marktplaats niets meer voor je controleren.</>,
      <><b>Check de verkoper bij de politie.</b> Met <Out href="https://www.politie.nl/aangifte-of-melding-doen/controleer-handelspartij.html">Check de (ver)koper</Out> op politie.nl zie je of er meldingen zijn over een rekeningnummer, telefoonnummer of e-mailadres. Geen meldingen is geen garantie.</>,
      <><b>Twijfel je over een link?</b> Check hem op <Out href="https://www.checkjelinkje.nl/">checkjelinkje.nl</Out> voordat je hem opent.</>,
    ] as ReactNode[],
    more: <>Meer tips staan bij Marktplaats zelf: <Out href="https://www.marktplaats.nl/m/betaalfraude/">Voorkom betaalfraude</Out>.</> as ReactNode,
    scammedTitle: 'Opgelicht? Dit doe je meteen',
    scammed: [
      <><b>Bel je bank</b>, op het nummer op je bankpas of op de site van je bank. Soms kan een betaling nog worden tegengehouden. Heb je je bankgegevens op een nepsite ingevuld? Zeg dat er meteen bij.</>,
      <><b>Maak screenshots</b> van de advertentie, het profiel van de verkoper en jullie gesprek, en schrijf het advertentienummer op.</>,
      <><b>Meld de advertentie en de verkoper</b> bij Marktplaats.</>,
      <><b>Doe aangifte</b> bij de politie. Dat kan online met DigiD: <Out href="https://www.politie.nl/aangifte-of-melding-doen/aangifte-van-internetoplichting-niets-ontvangen.html">als koper</Out> of <Out href="https://www.politie.nl/aangifte-of-melding-doen/aangifte-van-internetoplichting-geen-geld-gekregen.html">als verkoper</Out>.</>,
      <><b>Meld het bij de <Out href="https://www.fraudehelpdesk.nl/">Fraudehelpdesk</Out>.</b> Die helpt je verder en waarschuwt anderen.</>,
    ] as ReactNode[],
    cta: 'Marktplaats Monitor geeft elke advertentie die we vinden een risicoscore, met de redenen erbij. Dat is een schatting, geen garantie. Blijf deze tips dus gebruiken.',
  }),

  contact: {
    title: 'Contact',
    lead: 'Een vraag, een fout, of iets over je gegevens? Mail ons. We antwoorden meestal binnen een paar werkdagen.',
    copy: 'Kopiëren',
    copied: 'Gekopieerd',
    copiedStatus: 'Het e-mailadres is gekopieerd.',
    whyTitle: 'Waar je ons voor kunt mailen',
    why: [
      'Vragen over je account of de app',
      'Je gegevens inzien, laten aanpassen of laten wissen',
      'Je bent verkoper op Marktplaats en wilt dat we je gegevens wissen. Stuur dan de link naar je profiel of naar een advertentie mee.',
      'Misbruik of een beveiligingsprobleem melden. Beschrijf hoe we het kunnen nadoen. We maken niets openbaar zonder met je te overleggen.',
    ],
    selfTitle: 'Dit kun je ook zelf',
    // Each with a link in it: the text before, the link and the page it opens.
    self: [['Je account verwijderen, op je ', 'accountpagina', routes.account], ['Een ', 'nieuw wachtwoord aanvragen', routes.forgot]] as [string, string, string][],
    whoTitle: 'Wie we zijn',
    notMarktplaats: 'Marktplaats Monitor is niet verbonden aan Marktplaats. Heb je een vraag over een koop of over je account op Marktplaats? Neem dan contact op met Marktplaats.',
  },

  notFound: {
    title: 'Deze pagina bestaat niet',
    tabTitle: 'Pagina niet gevonden',
    lead: 'Misschien is de link oud, of zit er een typfout in het adres.',
    elsewhere: ({ Page }: Parts) => <>Of kijk bij <Page to={routes.tips}>Tips tegen oplichting</Page> of <Page to={routes.contact}>Contact</Page>.</>,
  },
};

const en: typeof nl = {
  placeholders: {
    name: '[name]', address: '[address]', kvk: '[KvK number]', email: '[contact@domain.nl]', privacyDate: '[date]', termsDate: '[date]',
    emailProvider: '[email service]', emailProviderCountry: '[country]', aiProvider: '[AI service]', aiProviderCountry: '[country]',
    aiTransferBasis: '[the EU-US Data Privacy Framework / the European Commission’s standard contractual clauses]',
    backupProvider: '[backup service]', backupCountry: '[country]',
  },
  kvk: 'KvK (Chamber of Commerce) number',
  toDashboard: 'Go to your dashboard',
  toDashboardShort: 'Dashboard',
  toHome: 'Go to the homepage',
  appFooter: 'About Marktplaats Monitor',
  termsShort: 'Terms',
  legal: {
    version: (n: number, date: ReactNode) => <>Version {n} · applies from {date}</>,
    summary: 'In short',
    toc: 'On this page',
    translation: ({ Dutch }: Parts) => <>This is a translation. If it differs from the <Dutch>Dutch version</Dutch>, the Dutch version applies.</>,
  },

  privacy: ({ F, Mail, Out, Page, Who }: Parts): Legal => ({
    title: 'Privacy policy',
    version: 2,
    date: 'privacyDate',
    summary: [
      'We keep your email address, an unreadable version of your password and the products you track.',
      'We don’t sell data and we show no ads.',
      'No tracking and no advertising cookies.',
      'You delete your account yourself, on your account page.',
      'Admins can let the AI buyer negotiate with sellers. We keep their texts until 90 days after such a conversation ends, the rest a year.',
    ],
    sections: [
      { id: 'wie-we-zijn', title: 'Who we are', body: <>
        <p>Marktplaats Monitor is a free service that searches Marktplaats for you. <Who />, is responsible for the data on this page. Questions? Email <Mail />.</p>
        <p>Marktplaats Monitor does not belong to Marktplaats and is not affiliated with it.</p>
      </> },
      { id: 'wat-we-bewaren', title: 'What we keep about you', body: <>
        <ul>
          <li><b>Your account:</b> your email address, your password as an unreadable hash (we can’t read it ourselves), when you created your account and last signed in, whether you are an admin, and your language (Dutch or English), for the app and your alerts. If you delete your account, or an admin blocks it, we also keep when. Until you confirm your email address, your sign-up is kept apart and there is no account yet. If you already typed a product on the homepage, we keep it with your sign-up.</li>
          <li><b>What you track:</b> the products you track, with your search words, your maximum price, your postcode and search radius if you fill them in, and your other settings. Also the listings we found for you, and the deals the app kept for you from them. If you do a price check, we keep your search words and the result for a day. We keep a log of every search we send to Marktplaats for 30 days, with the search words and the postcode.</li>
          <li><b>Signing in:</b> a session for every browser you are signed in on. The cookie holds a random code; we only keep a hash of it.</li>
          <li><b>A new email address:</b> if you change your email address, the new address until you click the link in our email. After that your old address, so you can change it back.</li>
          <li><b>Telegram, if you connect it:</b> the number of your chat with our bot (the chat ID) and the name Telegram gives us with it.</li>
          <li><b>The AI buyer (for admins only, for now):</b> it negotiates with sellers on Marktplaats for you, within the Koopregels (buying rules) you set per product. Then we keep:
            <ul>
              <li>your Koopregels, and your settings for the AI buyer: the first name it signs with, when you can pick up, and how much it may spend per day or per week;</li>
              <li>every negotiation: the messages and bids between you or the AI buyer and the seller, why the AI buyer did something, its questions to you and your answers, and a pickup appointment with the place and the seller’s name. A trial run, in which nothing goes to the seller, is a negotiation too;</li>
              <li>your Marktplaats session, with which it sends messages and bids for you: the cookies, your browser (the user agent) and a security code, encrypted, with your Marktplaats user number and how many requests we sent that day;</li>
              <li>which messages about a negotiation we sent you in Telegram, and an answer you type there yourself, until it is sent or expires.</li>
            </ul>
            The messages can also hold your own address or phone number, if you or the seller write it.</li>
          <li><b>Emails we send you:</b> to which address, when and why (for example your code when you sign up). We delete the content as soon as the email is sent.</li>
          <li><b>A message through the site:</b> if you send us a question under “Any questions?” on the homepage, it goes as an email with your email address to our own mailbox, so we can answer you. In our database the message stays only until it is sent. In our mailbox we keep it as long as we need to handle your question.</li>
          <li><b>Your IP address:</b> to stop anyone from guessing passwords or creating accounts in bulk, we count attempts per IP address. Our web server also keeps a log of requests: IP address, time, which page and which browser you use (the user agent). We use it to look into outages and attacks.</li>
        </ul>
        <p>We don’t ask for your address, phone number or payment details, and we use no analytics services. We ask for your first name only for the AI buyer, which signs with it.</p>
      </> },
      { id: 'waarom', title: 'Why we may do this', body: <>
        <ul>
          <li><b>Your account, what you track, your alerts, the emails about your account and the AI buyer</b> are needed to provide the service you use (article 6(1)(b) GDPR).</li>
          <li><b>The counts per IP address and the log</b> are how we protect the service and your account. That is our legitimate interest (article 6(1)(f) GDPR).</li>
          <li><b>A message you send us through the site</b> is used to answer you. That is our legitimate interest (article 6(1)(f) GDPR).</li>
        </ul>
        <p>We don’t use your data for advertising, and we sell it to no one.</p>
      </> },
      { id: 'ontvangers', title: 'Who else gets your data', body: <>
        <p><b>Admins</b> of Marktplaats Monitor see a list of the accounts in the app: the email address, the language, when the account was created and last signed in, how many products it tracks, on how many devices it is signed in, and sign-ups that aren’t confirmed yet. They can sign an account out everywhere, send it a link for a new password, and block or delete it. They do this only to run the service and against abuse.</p>
        <p>We work with these parties. Each gets only what its task needs. We have a data processing agreement with Hetzner, <F k="emailProvider" /> and <F k="aiProvider" />.</p>
        <ul>
          <li><b>Hetzner Online GmbH</b> (Germany) runs our servers, in its data centre in Falkenstein, Germany. The encrypted backups are kept by <F k="backupProvider" /> in <F k="backupCountry" />.</li>
          <li><b><F k="emailProvider" /></b> (<F k="emailProviderCountry" />) sends our emails, such as your sign-up code, the link for a new password and the messages you send us through the site. It gets your email address and the email itself.</li>
          <li><b><F k="aiProvider" /></b> (<F k="aiProviderCountry" />) reads listings for the scam check. It gets the listing (the text, the photos, the place with its coordinates and the seller’s details), a few comparable listings, and the name of another seller who already used the same photo. If you filled in a postcode, also how far the listing is from it, in whole kilometres. Your postcode itself, your email address and the rest of your account are not sent.
            <br />For the AI buyer, <F k="aiProvider" /> also works out the next step of a negotiation. Then it gets the listing’s title and asking price, what the price and scam checks found, the conversation with the seller, your answers, and from your Koopregels and settings your maximum price, your first name, when you can pick up, how far you want to travel and how far the listing is from your postcode. After an appointment, also the pickup time and the seller’s name. We first replace phone numbers, email addresses, IBANs and addresses with a placeholder, where we recognise them. We don’t replace names.</li>
          <li><b>Telegram</b>, if you connect it, delivers your alerts. Telegram gets the alert: the listing, the price, the risk score and what we know about the seller. Our messages also name the products you track. The messages about your link and a test alert also contain your email address. If you use the AI buyer, Telegram also gets its questions to you, a message per negotiation on how it goes, and separate notices, for example about the pickup. They hold the listing’s title and asking price, your maximum price, the seller’s last message, the message the AI buyer wants to send, the bids, what you answer yourself, and a pickup appointment with the place and the seller’s name. Telegram’s own privacy policy applies to that.</li>
        </ul>
        <p><b>Marktplaats</b> gets your search: your search words and filters, and your postcode and search radius if you fill them in. Our servers send it, so without your email address or your IP address. If you use the AI buyer, Marktplaats also gets the messages and bids it sends for you, from your own account.</p>
        <p>We only give data to others when the law requires it, for example on an order from the police or a court.</p>
      </> },
      { id: 'buiten-de-eu', title: 'Outside the EU', body: <p>
        Your data is stored in the EU. The listings we have checked go to <F k="aiProvider" /> in <F k="aiProviderCountry" />. That is allowed because <F k="aiTransferBasis" /> applies to it. For the scam check, the only thing about you that goes with them is the distance to your postcode, if you filled one in. If you use the AI buyer, the negotiation goes there too, with what we list above. Telegram delivers messages through servers in several countries, including outside the EU. That is your own choice when you connect Telegram.
      </p> },
      { id: 'bewaartermijnen', title: 'How long we keep it', body: <Table head={['What', 'How long']} rows={[
        ['Your account and what you track, with your Koopregels', 'Until you delete your account. We keep a deleted account, so you can restore it by signing in again within 30 days. Want us to erase it? Email us, and we erase your email address, your password, your products, your negotiations and your Marktplaats session within a month.'],
        ['A negotiation of the AI buyer', 'While it runs. If nothing new comes in for 30 days, it stops; after a pickup appointment, an order or a payment, after 180 days. A trial run stops after a day without news. We erase the texts (messages, reasons, questions and answers) 90 days after it stopped, the rest a year after it stopped.'],
        ['The place and the seller’s name in a pickup appointment', '7 days after the pickup time, also if the appointment was moved or cancelled since. We then also take them out of our messages about that appointment in Telegram, if Telegram lets us. If the seller wrote them in a message of their own, they stay in it until the texts are erased.'],
        ['Your Marktplaats session', 'Until you disconnect it, Marktplaats signs you out or blocks you, you are no longer an admin, or you delete your account. After that we only keep how many requests we sent that day; that count starts again every day.'],
        ['Messages about the AI buyer in Telegram', 'When the texts of the negotiation are erased, or it is deleted, we change them to “This message is no longer current.”, if Telegram lets us. Telegram may still have its own copy.'],
        ['An email address you change', 'The new address until you click the link, and two days at most. Your old address eight more days after that: seven to change it back, and one before we delete it.'],
        ['A sign-up you don’t confirm', 'Until a day after your last code expired. A code works for an hour.'],
        ['A price check', 'One day'],
        ['The log of searches sent to Marktplaats', '30 days'],
        ['A session', 'Until you sign out, and one year at most. We delete an expired session the next time anyone signs in.'],
        ['Counts per IP address', 'Until no attempt was added for two hours. We delete them the next time anyone signs in.'],
        ['The web server’s log', '14 days'],
        ['Details of emails sent', '30 days. We delete the content right after sending.'],
        ['Backups', '30 days. After that, what we deleted is gone from the backups too.'],
      ]} /> },
      { id: 'cookies', title: 'Cookies', body: <>
        <p>We only set cookies the site needs to work. Those need no consent, which is why you see no cookie banner.</p>
        <Table head={['Cookie', 'What for', 'How long']} rows={[
          [<code>mp_session</code>, 'Keeps you signed in', 'Until you sign out, and one year at most'],
          [<code>mp_signup</code>, 'Remembers, while you sign up, in which tab you enter your code', 'One hour'],
          [<code>lang</code>, 'Remembers whether you want the site in Dutch or in English', 'One year'],
          [<code>mp_oauth_state</code>, 'Only for admins, when connecting a Marktplaats account', 'Ten minutes'],
        ]} />
        <p>Your browser also keeps a few things in localStorage: when you last opened the app (<code>last-visit-ms</code>), so we can show what’s new, whether you hide likely scams among your deals (<code>hide-likely-scams</code>), whether you were signed in last time (<code>signed-in</code>), so the page doesn’t jump while it loads, whether you collapsed the sidebar (<code>sidebar-collapsed</code>), and when you dismissed the Telegram tip (<code>telegram-later-ms</code>). If you open a link from our email, your browser keeps its code in sessionStorage until you close the tab. All of this stays on your own device and is not sent to us.</p>
        <p>We load nothing from other sites: no third-party fonts, scripts, videos or images.</p>
      </> },
      { id: 'verkopers', title: 'Data of sellers on Marktplaats', body: <>
        <p>Do you sell on Marktplaats? Then we may have data about you too, even if you have no account with us.</p>
        <ul>
          <li><b>What:</b> from public listings that match what our users search for: the title, the text, the price, the place and the coordinates Marktplaats gives with it, and the links to the photos. From your seller profile: your name as it appears on Marktplaats, how long you have been active, your reviews, and whether Marktplaats checked your bank account, phone number or ID. For some photos we keep a fingerprint, so we can see whether the same photo turns up at another seller. We don’t keep the photos themselves.</li>
          <li><b>If the AI buyer negotiates with you:</b> a user can let the AI buyer negotiate with you for them, through the messages on Marktplaats. Then we also keep what you write to it and what it writes to you, the bids, your seller number, and after an appointment the place and the name you give for the pickup. What you write, and the place and the name, we get from you, in your messages. Your seller number and your bids we get through Marktplaats, and what the AI buyer writes and bids comes from the user it negotiates for.</li>
          <li><b>Why:</b> to help our users recognise scams and see what a fair price is, and to negotiate with you for a user who asks for it. That is a legitimate interest (article 6(1)(f) GDPR). We weighed that this affects your privacy little: the listings are already public, we publish nothing again and we use it only for this. A negotiation is not public, but it is a conversation you have with a buyer about your own listing, through the messages Marktplaats has for that. We keep it only for that purchase: the texts until 90 days after it ends, and a pickup address until 7 days after the pickup time.</li>
          <li><b>Who sees it:</b> only users who track such a product, in their own dashboard and alerts (through Telegram, if they connected it), and <F k="aiProvider" /> for the check. A negotiation is seen only by the user it is for, in the app and in Telegram, and by <F k="aiProvider" />, which works out the next step. For that we replace phone numbers, email addresses, IBANs and addresses with a placeholder, where we recognise them; names we don’t. <F k="aiProvider" /> is in <F k="aiProviderCountry" />. That is allowed because <F k="aiTransferBasis" /> applies to it.</li>
          <li><b>The risk score</b> is an estimate about one listing, not a judgement of you as a person. It has no consequences outside our app.</li>
          <li><b>How long:</b> we delete listings and sellers we haven’t seen for 90 days. A listing the app kept as a good deal, and its seller, we delete a year after we last saw it. We delete photo fingerprints after 180 days, the result of a price check after one day, and our log of searches after 30 days. A negotiation with you we keep as listed under <a href="#bewaartermijnen">How long we keep it</a>: the texts until 90 days after it stopped, the rest a year, and the place and the name in a pickup appointment until 7 days after the pickup time.</li>
          <li><b>Objecting:</b> email us (<Mail />) the link to your profile or to a listing. We first check that the account is yours. Then we delete what we have about you, saved deals, price checks and negotiations included (and the messages about them in Telegram), and skip your listings from then on, for the AI buyer too. For that we keep only your seller number. A negotiation where we don’t know your seller number, on a listing we no longer have, goes after its year. We reply within a month.</li>
          <li><b>Your other rights:</b> to see what we have about you, or have it erased or restricted, email us the same way. If you disagree with how we handle your data, you can also complain to the <Out href="https://www.autoriteitpersoonsgegevens.nl">Autoriteit Persoonsgegevens</Out> (the Dutch Data Protection Authority).</li>
        </ul>
      </> },
      { id: 'beveiliging', title: 'Security', body: <ul>
        <li>The connection to the site is always encrypted (HTTPS).</li>
        <li>We keep passwords only as a hash, with PBKDF2 and 600,000 rounds.</li>
        <li>Only the people who run the service can reach the servers, and each part can reach only the data it needs.</li>
        <li>If something does go wrong with your data, we report it to the Dutch Data Protection Authority within 72 hours, and email you if it puts you at risk.</li>
      </ul> },
      { id: 'rechten', title: 'Your rights', body: <>
        <ul>
          <li><b>Access:</b> you see most of it yourself in the app. Want everything we have about you? Email us.</li>
          <li><b>Correction:</b> you change your email address and password yourself on your <Page to={routes.account}>account page</Page>.</li>
          <li><b>Erasure:</b> email us, and we erase your account within a month. If you delete your account yourself on your <Page to={routes.account}>account page</Page>, everything stops at once, but we keep your data until you ask us to erase it.</li>
          <li><b>Objection and restriction:</b> email us.</li>
          <li><b>Portability:</b> we send you your data as a file.</li>
        </ul>
        <p>We reply within a month. To check that the request comes from you, we reply to your account’s email address. Our address is on the <Page to={routes.contact}>Contact</Page> page.</p>
        <p>Don’t agree with how we handle your data? Email us first. You can also complain to the <Out href="https://www.autoriteitpersoonsgegevens.nl/en">Dutch Data Protection Authority</Out> (Autoriteit Persoonsgegevens).</p>
      </> },
      { id: 'wijzigingen', title: 'Changes', body: <p>When we change this policy, the new version is here, with its date. For a big change we email you beforehand. We send you an older version on request.</p> },
    ],
  }),

  terms: ({ F, Mail, Page }: Parts): Legal => ({
    title: 'Terms and conditions',
    version: 2,
    date: 'termsDate',
    summary: [
      'Marktplaats Monitor is free and searches Marktplaats for you.',
      'Prices and risk scores are estimates. You decide, and you buy yourself.',
      'If you use the AI buyer, what it agrees within your Koopregels is your agreement.',
      'We don’t belong to Marktplaats.',
      'Don’t use the service to harass others or to abuse the system.',
    ],
    sections: [
      { id: 'over', title: 'About these terms', body: <p>These terms apply when you use Marktplaats Monitor. Marktplaats Monitor is offered by <F k="name" />, <F k="address" /> (“we”). When you create an account, you accept these terms. How we handle your data is in our <Page to={routes.privacy}>privacy policy</Page>.</p> },
      { id: 'wat-we-doen', title: 'What Marktplaats Monitor does', body: <>
        <p>We search Marktplaats for listings of the products you track. We show what comparable listings ask, and we estimate how likely a scam is. If you connect Telegram, you get an alert for new listings.</p>
        <p>Admins can also use the AI buyer; for other accounts it is still off. It then negotiates with sellers for you, through the messages on Marktplaats, from your own account and within the Koopregels (buying rules) you set per product. If it wants to go further than your Koopregels allow, it asks you first. What it writes and agrees for you is your message and your agreement with the seller: if it agrees on a price, you have agreed with the seller to buy it for that price. You can always pause or stop it.</p>
        <p>Beyond that, we buy nothing for you and arrange no payments. You arrange paying and picking up yourself with the seller.</p>
        <p>The service is free. If we ever charge for something, you hear about it beforehand and choose yourself whether you want it.</p>
      </> },
      { id: 'niet-van-marktplaats', title: 'Not from Marktplaats', body: <p>Marktplaats Monitor is a separate service. We are not affiliated with Marktplaats and don’t work on its behalf. Marktplaats is a brand of the owner of Marktplaats. Your purchase is governed by the rules of Marktplaats and what you agree with the seller.</p> },
      { id: 'account', title: 'Your account', body: <ul>
        <li>You are 16 or older.</li>
        <li>You have one account, with an email address of your own.</li>
        <li>You keep your password secret. Think someone else can get into your account? Change your password, sign out everywhere on your <Page to={routes.account}>account page</Page> and email us.</li>
        <li>How many products you can track at once is shown in the app. If we change that limit, you see it there.</li>
      </ul> },
      { id: 'disclaimer', title: 'Estimates, not guarantees', body: <ul>
        <li><b>The risk score</b> is an estimate based on what we see: the seller, the photos, the place, the price and an AI check of the text. A low score doesn’t mean a listing is safe. A high score doesn’t mean a seller is a scammer.</li>
        <li><b>Asking prices and price advice</b> come from listings on Marktplaats. They don’t say what something is worth, or what it sells for.</li>
        <li><b>We can miss listings or report them late</b>, for example during an outage or if Marktplaats blocks us.</li>
        <li><b>Always check a listing and the seller yourself.</b> Never pay through a link from the seller or outside Marktplaats. Read our <Page to={routes.tips}>tips against scams</Page> too.</li>
        <li><b>Links to other sites</b>, such as Marktplaats, are not ours. We are not responsible for what is there.</li>
      </ul> },
      { id: 'wat-niet-mag', title: 'What is not allowed', body: <ul>
        <li>using the service to harass sellers or other people</li>
        <li>taking sellers’ data out of the service to store, publish or sell it</li>
        <li>using the site or the API automatically</li>
        <li>creating more accounts to get around the limits</li>
        <li>trying to break in, overload the service or get around its security. Found a security problem? Report it to us (see <Page to={routes.contact}>Contact</Page>) and don’t make it public before we have fixed it.</li>
        <li>anything else the law doesn’t allow</li>
      </ul> },
      { id: 'regels', title: 'If you break the rules', body: <p>Then we may pause or close your account. We email you why, unless that would harm security or an investigation. Don’t agree? Email us, and we will look at it again.</p> },
      { id: 'beschikbaarheid', title: 'Availability and changes', body: <p>We do our best to keep the service working well, but we don’t promise that it always works. We may change the service, remove parts of it or stop it altogether. If we stop altogether, we email you at least 30 days beforehand. If we have to stop at once, for example because Marktplaats demands it, we email you as soon as we can.</p> },
      { id: 'aansprakelijkheid', title: 'Liability', body: <p>Marktplaats Monitor is free. We are not liable for damage from a purchase you make, a listing we miss or report late, an estimate that is wrong, or something the AI buyer writes or agrees for you within your Koopregels, unless we cause that damage on purpose or through gross negligence. This doesn’t limit the rights the law always gives you as a consumer.</p> },
      { id: 'opzeggen', title: 'Closing your account', body: <p>You can always delete your account yourself, on your <Page to={routes.account}>account page</Page>. What happens to your data then is in the <Page to={routes.privacy}>privacy policy</Page>.</p> },
      { id: 'wijzigingen', title: 'When these terms change', body: <p>We may change these terms. If a change is to your disadvantage, we email you at least 30 days before it takes effect. If you don’t want the new terms, you can delete your account in that time. If you keep using the service after that, the new terms apply.</p> },
      { id: 'recht', title: 'Law and disputes', body: <p>Dutch law applies to these terms. Have a complaint? Email us first (<Mail />), and we will look for a solution together. If we can’t agree, you can go to court. If you live in another EU country, you keep the protection its law gives you as a consumer.</p> },
    ],
  }),

  tips: ({ Out }: Parts) => ({
    title: 'Tips against scams',
    lead: 'How to recognise a suspicious listing, and how to pay safely.',
    intro: 'Almost every scam on Marktplaats comes down to one thing: you pay before you have the product, or outside Marktplaats. With these tips you see it in time.',
    signsTitle: 'The signs we see most',
    signs: [
      ['photos', 'A photo another seller already used', <>Scammers copy photos from real listings. We notice when the same photo was already used by another seller. You can check yourself too: look the photo up with <Out href="https://lens.google.com">Google Lens</Out> or <Out href="https://tineye.com">TinEye</Out>.</>],
      ['account', 'A new account with no reviews', 'Everyone starts somewhere, but an account a few days old selling something expensive is a reason to take extra care. Also check whether Marktplaats verified the seller’s bank account, phone number or ID.'],
      ['parcel', 'Shipping only, no pickup', 'Doesn’t the seller want you to come by, even when you live nearby? Then maybe they don’t want you to see the product.'],
      ['far', 'Far away, on the edge of the country', 'A seller who lives far away has a good reason to only ship. Take extra care with how you pay.'],
      ['link', 'A payment link outside Marktplaats', <>Does the seller send a link to pay, or ask you to transfer one cent “to verify”? That is almost always a fake site after your bank details. Real Marktplaats links start with <code>www.marktplaats.nl</code>. Marktplaats never asks for your email address or phone number in Messages.</>],
      ['tag', 'A price that’s too good to be true', 'Is the price far below what others ask? Then the product most likely doesn’t exist. For every listing we show what comparable listings ask.'],
    ],
    payTitle: 'How to pay safely',
    pay: [
      <><b>Pick the product up</b>, and pay only once you have seen and tried it. Meet in a busy place, or take someone along, if you don’t trust it.</>,
      <><b>Does it need shipping? Then use Marktplaats’ <Out href="https://www.marktplaats.nl/m/kopersbescherming/">Buyer Protection</Out></b> (Kopersbescherming). You pay a small percentage of the price, and the money is held in an escrow account until the parcel is delivered and you have been able to check it. Buyer Protection doesn’t apply to pickup.</>,
      <><b>Keep the conversation in Messages</b> on Marktplaats, and never pay through a link the seller sends you. Outside Marktplaats, Marktplaats can no longer check anything for you.</>,
      <><b>Check the seller with the police.</b> With <Out href="https://www.politie.nl/aangifte-of-melding-doen/controleer-handelspartij.html">Check de (ver)koper</Out> on politie.nl (in Dutch) you see whether there are reports about a bank account, phone number or email address. No reports is no guarantee.</>,
      <><b>Not sure about a link?</b> Check it on <Out href="https://www.checkjelinkje.nl/">checkjelinkje.nl</Out> before you open it.</>,
    ],
    more: <>Marktplaats itself has more tips: <Out href="https://www.marktplaats.nl/m/betaalfraude/">Voorkom betaalfraude</Out> (in Dutch).</>,
    scammedTitle: 'Scammed? Do this right away',
    scammed: [
      <><b>Call your bank</b>, on the number on your bank card or on your bank’s website. Sometimes a payment can still be stopped. Did you enter your bank details on a fake site? Say so right away.</>,
      <><b>Take screenshots</b> of the listing, the seller’s profile and your conversation, and write down the listing number.</>,
      <><b>Report the listing and the seller</b> to Marktplaats.</>,
      <><b>Report it to the police.</b> You can do that online with DigiD: <Out href="https://www.politie.nl/aangifte-of-melding-doen/aangifte-van-internetoplichting-niets-ontvangen.html">as a buyer</Out> or <Out href="https://www.politie.nl/aangifte-of-melding-doen/aangifte-van-internetoplichting-geen-geld-gekregen.html">as a seller</Out> (in Dutch).</>,
      <><b>Report it to the <Out href="https://www.fraudehelpdesk.nl/">Fraudehelpdesk</Out>.</b> It helps you further and warns others.</>,
    ],
    cta: 'Marktplaats Monitor gives every listing we find a risk score, with the reasons. It’s an estimate, not a guarantee, so keep using these tips.',
  }),

  contact: {
    title: 'Contact',
    lead: 'A question, a mistake, or something about your data? Email us. We usually reply within a few working days.',
    copy: 'Copy',
    copied: 'Copied',
    copiedStatus: 'The email address was copied.',
    whyTitle: 'What you can email us about',
    why: [
      'Questions about your account or the app',
      'Seeing, correcting or deleting your data',
      'You sell on Marktplaats and want us to delete your data. Send the link to your profile or to a listing along.',
      'Reporting abuse or a security problem. Describe how we can reproduce it. We make nothing public without talking to you.',
    ],
    selfTitle: 'You can also do this yourself',
    self: [['Deleting your account, on your ', 'account page', routes.account], ['', 'Asking for a new password', routes.forgot]],
    whoTitle: 'Who we are',
    notMarktplaats: 'Marktplaats Monitor is not affiliated with Marktplaats. Have a question about a purchase or your account on Marktplaats? Contact Marktplaats.',
  },

  notFound: {
    title: 'This page doesn’t exist',
    tabTitle: 'Page not found',
    lead: 'Maybe the link is old, or there is a typo in the address.',
    elsewhere: ({ Page }: Parts) => <>Or have a look at <Page to={routes.tips}>Tips against scams</Page> or <Page to={routes.contact}>Contact</Page>.</>,
  },
};

// A table in the legal pages, with the first cell of each row as its header.
function Table({ head, rows }: { head: string[]; rows: ReactNode[][] }) {
  return <div className="site-table"><table>
    <thead><tr>{head.map(cell => <th key={cell} scope="col">{cell}</th>)}</tr></thead>
    <tbody>{rows.map((row, index) => <tr key={index}>{row.map((cell, column) => column ? <td key={column}>{cell}</td> : <th key={column} scope="row">{cell}</th>)}</tr>)}</tbody>
  </table></div>;
}

export default { nl, en };
