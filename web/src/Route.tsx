import { Fragment, type ReactNode } from 'react';
import type { Crossing, Destination, Location } from './report';
import { crossingText, orUnknown, placeName, visible } from './text';

export type RouteTone = 'confirmed' | 'likely' | 'domestic' | 'unknown' | 'gap';

export function locationTone(location: Location, gap?: boolean): RouteTone {
  if (gap) return 'gap';
  const { left_quebec: q, left_canada: c } = location;
  if ((c.answer === 'yes' && c.grade === 'confirmed') || (q.answer === 'yes' && q.grade === 'confirmed')) {
    return 'confirmed';
  }
  if (c.answer === 'yes' || q.answer === 'yes') return 'likely';
  if (c.answer === 'no' && q.answer === 'no') return 'domestic';
  return 'unknown';
}

/** One road out: what travelled, who sent it, who got it, and the two borders on the way. */
export function Route(props: {
  what: ReactNode;
  workload: string;
  to: Destination;
  note?: ReactNode;
  gap?: boolean;
  interactive?: boolean;
  active?: boolean;
  onHover?: (hovered: boolean) => void;
}) {
  const { to } = props;
  const tone = locationTone(to.location, props.gap);
  const className = [
    'route',
    props.gap ? 'gap' : '',
    props.interactive ? 'interactive' : '',
  ]
    .filter(Boolean)
    .join(' ');
  return (
    <li
      className={className}
      data-tone={tone}
      data-active={props.active ? 'true' : undefined}
      onMouseEnter={props.onHover ? () => props.onHover!(true) : undefined}
      onMouseLeave={props.onHover ? () => props.onHover!(false) : undefined}
    >
      <div className="stop">
        <span className="label">{props.gap ? 'Contents' : 'Field'}</span>
        {props.what}
      </div>
      <div className="stop">
        <span className="label">Service</span>
        <strong translate="no">{orUnknown(props.workload, 'Service')}</strong>
      </div>
      <div className="stop">
        <span className="label">Vendor</span>
        <strong>{orUnknown(to.vendor, 'Vendor')}</strong>
        <Address to={to} />
      </div>
      <Border name="Left Quebec" crossing={to.location.left_quebec} />
      <Border name="Left Canada" crossing={to.location.left_canada} />
      <div className="stop place" data-answer={to.location.left_canada.answer} data-grade={to.location.left_canada.grade}>
        <span className="label">Place</span>
        <strong>{placeName(to.location)}</strong>
        {props.note}
      </div>
    </li>
  );
}

export const Address = ({ to }: { to: Destination }) => (
  <code translate="no">
    <bdi>
      {/* Lets a long host wrap after a dot instead of in the middle of a word. */}
      {visible(to.host || to.ip)
        .split(/(?<=\.)/)
        .map((part, i) => (
          <Fragment key={i}>
            {i > 0 && <wbr />}
            {part}
          </Fragment>
        ))}
    </bdi>
    :{to.port}
  </code>
);

const Border = ({ name, crossing }: { name: string; crossing: Crossing }) => (
  <div className="border" data-answer={crossing.answer} data-grade={crossing.grade}>
    <span className="border-name">{name}</span>{' '}
    <strong className="border-pill" data-answer={crossing.answer} data-grade={crossing.grade}>
      {crossingText(crossing)}
    </strong>
  </div>
);

export const Routes = ({ children, gap, firstLabel }: { children: ReactNode; gap?: boolean; firstLabel?: string }) => (
  <div className={gap ? 'map map-gap' : 'map'}>
    <div className="map-head" aria-hidden="true">
      <span>{firstLabel ?? (gap ? 'Contents' : 'Field')}</span>
      <span>Service</span>
      <span>Vendor</span>
      <span className="perimeter-col">Quebec border</span>
      <span className="perimeter-col">Canada border</span>
      <span>Place</span>
    </div>
    <ol>{children}</ol>
  </div>
);

export const Borders = ({ at }: { at: Location }) => (
  <span className="border-inline">
    Left Quebec:{' '}
    <strong className="crossing-chip" data-answer={at.left_quebec.answer} data-grade={at.left_quebec.grade}>
      {crossingText(at.left_quebec)}
    </strong>
    . Left Canada:{' '}
    <strong className="crossing-chip" data-answer={at.left_canada.answer} data-grade={at.left_canada.grade}>
      {crossingText(at.left_canada)}
    </strong>
    .
  </span>
);
