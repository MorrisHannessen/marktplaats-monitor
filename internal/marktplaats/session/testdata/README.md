# Marktplaats session fixtures

Requests and answers of a signed-in Marktplaats session, for the fake Marktplaats server of #84 and the client of #75. How they were found is in [A signed-in Marktplaats session](../../../../docs/BUYER-SESSION.md). Read them from this folder; don't copy them.

## One file per exchange

`<area>-<action>-<case>.json`, with:

- `source`:
  - `recorded`: seen on the real site, values replaced;
  - `public-doc`: from the site's own JavaScript or Marktplaats' public docs, not sent yet;
  - `synthetic`: made up to the known shape, because the real answer was never seen.
- `recorded`: the date it was found.
- `request`: `method`, `url`, the `headers` that matter, and `body` (JSON, or `null`).
- `response`: `status`, the `headers` that matter, and `body` (JSON, a string, or `null`).
- `varies`: the fields that change from call to call, as dotted paths.
- `assumed`: the parts of a `recorded` or `public-doc` file that were not seen, such as `response.status`. A `synthetic` file is assumed as a whole.
- `notes`: anything else to know.

There are 8 `recorded`, 13 `public-doc` and 10 `synthetic` files.

`flows.json` lists the fixtures in the order a fake server plays them. A step starting with `seller:` is something the seller does.

## Placeholders

No real value is in these files. In their place:

| Placeholder | Stands for |
|---|---|
| `<COOKIE:session>` | the HttpOnly session cookies (names not measured) |
| `<COOKIE:aws-waf-token>` | the AWS WAF token cookie |
| `<XSRF_TOKEN>` | the `x-mp-xsrf` value from the page's `__CONFIG__.xsrfToken` |
| `<TOKEN>`, `<HASH>`, `<TIMESTAMP>` | any other token, hash or time stamp |
| `<USER_ID>`, `<OTHER_USER_ID>`, `<SELLER_ID>` | the account's own ID, another user's, the seller's (numbers on the real site) |
| `<ENCRYPTED_USER_ID>` | the account's ID as `/identity/v2/api/user` gives it; how it relates to `<USER_ID>` is not known |
| `<LISTING_ID>` | a listing ID such as `m123…` or `a123…` |
| `<CONVERSATION_ID>`, `<MESSAGE_ID>`, `<BID_ID>`, `<PAYMENT_REQUEST_ID>`, `<VERIFICATION_ID>`, `<ADDRESS_ID>` | the IDs of those things |
| `<OTHER_BID_ID>` | another user's bid |
| `<EMAIL>`, `<PASSWORD>`, `<NAME>`, `<PHONE>`, `<TEXT>`, `<TITLE>` | personal data and message text |
| `<PAYMENT_PROVIDER>`, `<BANK_BIC>`, `<SHIPPING_OPTION>`, `<THREATMETRIX_DOMAIN>`, `<HTML>` | values that were not seen |

## What the test checks

`fixtures_test.go` fails when:

- a file in this folder is not `.json` or `.md` (raw captures stay out of the repo);
- anything looks like an email address, a phone number, a postcode, an IBAN (also in groups), a token, base64, an HTML character reference, a long number, or a placeholder not in the table above;
- a field named like an ID, a name, a text, an address, a place, a link or a secret holds anything but a placeholder, an empty value or `-1` (a `…Count` field may hold a number); in an array, every element is checked;
- a path segment of a request URL or a `location` header is not an endpoint name or a placeholder, a query value is not a placeholder or a path, or a tRPC `input` holds such a field;
- a header other than `content-type`, `accept`, `vary`, `cache-control`, `x-cache`, `location`, `retry-after` and `x-amzn-waf-action` holds anything but placeholders.

The few public values it lets through (bank names and codes, Marktplaats' fixed error texts, the pay link's shape) are listed in the test by path and value. Add a placeholder rather than an exception. A failing test names the file, the path and the kind of match, never the value.

## Not here yet

These wait for the test listing of a second account:

- starting a chat twice, sending the same text twice, and the same bid twice;
- a bid on a sold or removed listing;
- the SMS code step of the login, and a wrong code;
- how the session is renewed;
- the page that gives the `x-mp-xsrf` token, and a change sent without it or with an old one;
- the shipping options of a listing;
- a real payment request in a chat (`chat-messages-payment-request` is made up), and the host of the pay link.
