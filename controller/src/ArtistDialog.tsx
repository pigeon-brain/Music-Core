import {useLayoutEffect, useRef, type ReactNode, type RefObject} from 'react';
import {lockPageScroll} from './navigation';
import {useBackAction} from './useBackAction';

type Props = {
  className: string;
  titleId: string;
  descriptionId?: string;
  saving: boolean;
  opener: RefObject<HTMLButtonElement | null>;
  close: () => void;
  children: ReactNode;
};

function tabStops(dialog: HTMLDialogElement) {
  return [...dialog.querySelectorAll<HTMLElement>('button,input,select,textarea,a[href],summary,[tabindex]')]
    .filter(element => element.tabIndex >= 0 && !element.matches(':disabled') && !element.closest('[inert]')
      && element.getClientRects().length > 0 && getComputedStyle(element).visibility === 'visible');
}

export default function ArtistDialog({className, titleId, descriptionId, saving, opener, close, children}: Props) {
  const panel = useRef<HTMLDialogElement>(null);
  useBackAction(true, close, true);

  useLayoutEffect(() => {
    const dialog = panel.current!;
    const trigger = opener.current;
    dialog.showModal();
    const unlock = lockPageScroll();
    return () => {
      dialog.close();
      unlock();
      if (trigger?.isConnected) trigger.focus({preventScroll: true});
    };
  }, [opener]);

  useLayoutEffect(() => {
    const dialog = panel.current!;
    if (saving) dialog.querySelector<HTMLElement>('[data-save-status]')?.focus({preventScroll: true});
    else if (!dialog.contains(document.activeElement)) tabStops(dialog)[0]?.focus({preventScroll: true});
  }, [saving]);

  return <dialog ref={panel} className={className} aria-labelledby={titleId} aria-describedby={descriptionId}
    onCancel={event => {event.preventDefault(); close();}}
    onKeyDown={event => {
      if (event.defaultPrevented) return;
      if (event.key === 'Escape') {
        event.stopPropagation();
        event.preventDefault();
        close();
      } else if (event.key === 'Tab') {
        const stops = tabStops(event.currentTarget);
        const first = stops[0], last = stops.at(-1);
        const active = document.activeElement;
        if (!first || active?.hasAttribute('data-save-status') || (event.shiftKey ? active === first : active === last)) {
          event.preventDefault();
          (event.shiftKey ? last : first)?.focus();
        }
      }
    }}
    onClick={event => {
      if (event.target !== event.currentTarget) return;
      const {left, right, top, bottom} = event.currentTarget.getBoundingClientRect();
      if (event.clientX < left || event.clientX > right || event.clientY < top || event.clientY > bottom) close();
    }}>
    {children}
  </dialog>;
}
