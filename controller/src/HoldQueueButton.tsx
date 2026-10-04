import {useEffect, useRef, useState, type ButtonHTMLAttributes} from 'react';

/** A hold shuffles only this batch. Release/click never submits it twice. */
export default function HoldQueueButton({action, disabled, className='', title, ...props}: Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'onClick'> & {
  action:(shuffle:boolean)=>void;
}) {
  const timer = useRef<ReturnType<typeof setTimeout>|null>(null), consumed = useRef(false);
  const [holding, setHolding] = useState(false);
  function cancel(abort=false) {
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = null;
    if (abort) consumed.current = true;
    setHolding(false);
  }
  useEffect(()=>{
    const blur = ()=>cancel(true);
    window.addEventListener('blur', blur);
    return ()=>{if (timer.current !== null) clearTimeout(timer.current); window.removeEventListener('blur', blur);};
  }, []);
  useEffect(()=>{if (disabled) cancel(true);}, [disabled]);
  return <button {...props} type="button" disabled={disabled} className={`${className}${holding ? ' is-holding' : ''}`}
    title={`${title || ''} (Hold to shuffle)`}
    onPointerDown={event=>{
      if (disabled || event.button !== 0 || !event.isPrimary) return;
      cancel(); consumed.current = false; setHolding(true);
      timer.current = setTimeout(()=>{timer.current=null; consumed.current=true; setHolding(false); action(true);},500);
    }}
    onPointerUp={()=>cancel()} onPointerCancel={()=>cancel(true)} onPointerLeave={()=>cancel(true)}
    onClick={event=>{const ignored=event.detail !== 0 && consumed.current; cancel(); consumed.current=false; if (!ignored) action(false);}}/>
}
