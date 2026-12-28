import { Fragment, type ReactNode } from 'react';
import type { Crossing, Destination, Location } from './report';
import { crossingText, orUnknown, placeName, visible } from './text';

/** One road out: what travelled, who sent it, who got it, and the two borders on the way. */
export function Route(props: { what: ReactNode; workload: string; to: Destination; note?: ReactNode; gap?: boolean }) {
  const { to } = props;
  return (
    <li className={props.gap ? 'route gap' : 'route'}>
      <div className="stop">
        <span className="label">{props.gap ? 'Contents' : 'Field'}</span>
        {props.what}
      </div>
      <div className="stop">
        <span className="label">Service</span>
        <strong>{orUnknown(props.workload, 'Service')}</strong>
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
  <code>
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
    <span className="border-name">{name}</span> <strong>{crossingText(crossing)}</strong>
  </div>
);

export const Routes = ({ children, gap, firstLabel }: { children: ReactNode; gap?: boolean; firstLabel?: string }) => (
  <div className="map">
    <div className="map-head" aria-hidden="true">
      <span>{firstLabel ?? (gap ? 'Contents' : 'Field')}</span>
      <span>Service</span>
      <span>Vendor</span>
      <span>Quebec border</span>
      <span>Canada border</span>
      <span>Place</span>
    </div>
    <ol>{children}</ol>
  </div>
);

export const Borders = ({ at }: { at: Location }) => (
  <>
    Left Quebec: <strong>{crossingText(at.left_quebec)}</strong>. Left Canada:{' '}
    <strong>{crossingText(at.left_canada)}</strong>.
  </>
);
