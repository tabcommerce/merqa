# Checking a company location's VAT registration

Use the location's two-letter country code and tax ID. Spaces, dots and hyphens
are removed for lookup. A matching VAT prefix is optional. The result describes
the registration check only. It does not establish a customer's identity or
grant a tax exemption.

## Registries

- EU member states use the European Commission's [VIES service](https://ec.europa.eu/taxation_customs/vies/checkVatService.wsdl).
  No client credentials are required. For Greece, use country `GR` and VAT prefix
  `EL`. For Northern Ireland, use country `GB` and prefix `XI`. VIES checks VAT
  registration for intra-Community transactions.
- Other `GB` numbers use the [HMRC Check a UK VAT number API, version 2](https://developer.service.hmrc.gov.uk/api-documentation/docs/api/service/vat-registered-companies-api/2.0).
  HMRC accepts 9 or 12 digits. Merqa uses the simple registration lookup without
  a requester number or a consultation reference.

## UK configuration

Register an application with HMRC and obtain production access to Check a UK
VAT number. Supply `MERQA_HMRC_CLIENT_ID` and `MERQA_HMRC_CLIENT_SECRET` to
the server process through its protected secret configuration and restart the
server. Keep credentials out of the browser, repository, logs and store data.
The server uses HMRC's [client credentials grant](https://developer.service.hmrc.gov.uk/api-documentation/docs/authorisation/application-restricted-endpoints)
with the `read:vat` scope. It keeps the application token in memory until shortly
before expiry or a rejected token response.

## Results

| Result | Meaning |
| --- | --- |
| `valid` | The registry confirmed the submitted VAT number. |
| `invalid` | The format is invalid or the registry gave a negative result. Check the country and number. |
| `unavailable` | The registry could not confirm a result. Check HMRC credentials where applicable and retry later. |
| `not_applicable` | No tax ID was provided or the country is outside the supported jurisdictions. No request was sent. |

The checker sends only the country and VAT number to VIES or the number and
application authorization to HMRC. It discards the returned business name and
address. Allow outbound HTTPS to `ec.europa.eu` and `api.service.hmrc.gov.uk`
as needed. The check has an eight-second deadline, refuses redirects and does
not automatically retry. Run checks outside database transactions. Avoid
repeating lookups when an unrelated customer or company field changes.
