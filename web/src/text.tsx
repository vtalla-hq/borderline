import type { Crossing, Location } from './report';

const MAX_SHOWN = 1500;

/**
 * Makes invisible and direction-changing characters visible, so a report can't make
 * one address look like another, and stops stacks of accents from covering nearby text.
 */
export function visible(text: string): string {
  const shown = text
    .slice(0, MAX_SHOWN)
    .replace(
      /[\p{Cc}\p{Cf}\p{Cs}\p{Co}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]/gu,
      (c) => `[U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, '0')}]`,
    )
    .replace(/\p{M}{4,}/gu, (marks) => `[${[...marks].length} accents]`);
  return text.length > MAX_SHOWN ? `${shown} [${text.length - MAX_SHOWN} more characters not shown]` : shown;
}

/** Text from the report. `bdi` keeps right-to-left text from reordering its neighbours. */
export const Raw = ({ children }: { children: string }) => <bdi>{visible(children)}</bdi>;

export const Code = ({ children }: { children: string }) => (
  <code>
    <Raw>{children}</Raw>
  </code>
);

const FIELDS = new Map([
  ['given_name', 'Given name'],
  ['family_name', 'Family name'],
  ['email', 'Email'],
  ['phone', 'Phone'],
  ['sin', 'Social insurance number'],
  ['date_of_birth', 'Date of birth'],
  ['street_address', 'Street address'],
  ['postal_code', 'Postal code'],
  ['account_number', 'Account number'],
]);
export const fieldName = (f: string) => FIELDS.get(f) ?? visible(f);

const REASONS = new Map([
  ['bypassed_proxy', 'Skipped the proxy'],
  ['tls_not_intercepted', 'Encryption not opened'],
  ['unsupported_protocol', 'Unsupported protocol'],
  ['truncated', 'Cut short'],
  ['not_decoded', 'Not decoded'],
  ['limit_reached', 'Limit reached'],
]);
export const reasonName = (r: string) => REASONS.get(r) ?? visible(r);

const METHODS = new Map([
  ['vendor_hostname', 'Vendor’s own address'],
  ['ip_database', 'Location database'],
  ['none', 'No location evidence'],
]);
export const methodName = (m: string) => METHODS.get(m) ?? visible(m);

export const orUnknown = (text: string, what: string) => (text ? visible(text) : `${what} not known`);

const countries = new Intl.DisplayNames('en', { type: 'region' });
export function placeName({ country, region }: Location): string {
  const name = /^[A-Z]{2}$/.test(country) ? (countries.of(country) ?? country) : visible(country);
  return [visible(region), name].filter(Boolean).join(', ') || 'Place unknown';
}

export const crossingText = ({ answer, grade }: Crossing) =>
  answer === 'unknown' && grade === 'unknown' ? 'Unknown' : `${answer === 'yes' ? 'Yes' : answer === 'no' ? 'No' : 'Unknown'}, ${grade}`;

const times = new Intl.DateTimeFormat('en-CA', {
  dateStyle: 'medium',
  timeStyle: 'medium',
  hourCycle: 'h23',
  timeZone: 'UTC',
});
export const Time = ({ children }: { children: string }) => (
  <time dateTime={children}>{times.format(new Date(children))} UTC</time>
);
