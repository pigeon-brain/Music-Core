import {useRef, useState, type CSSProperties} from 'react';
import {Star} from 'lucide-react';
import './ratingStars.css';

export default function RatingStars({value, change, disabled=false, label='', size=18, spacing=0, showScore=false}: {
  value:number; change:(score:number)=>void; disabled?:boolean; label?:string; size?:number; spacing?:number; showScore?:boolean;
}) {
  const [preview, setPreview] = useState<number|null>(null);
  const pressedScore = useRef<number|null>(null);
  const shown = disabled ? value : preview ?? value;
  function pointScore(n:number, x:number, star:HTMLElement) {
    const box=star.getBoundingClientRect(), fraction=(x-box.left)/box.width;
    return fraction < .2 ? n-1 : fraction < .8 ? n-.5 : n;
  }
  return <div className={`rating-stars${preview !== null && !disabled ? ' is-previewing' : ''}`} role="group"
    aria-label={`별점 ${value || 0}점`} style={{'--star-size':`${size}px`, '--star-hit-size':`${size+spacing}px`, '--star-hit-height':showScore ? '44px' : '28px'} as CSSProperties}
    onPointerLeave={()=>setPreview(null)} onBlur={event=>{if (!event.currentTarget.contains(event.relatedTarget)) setPreview(null);}}>
    {[1,2,3,4,5].map(n=><span key={n} className="rating-star"
      onPointerMove={event=>{if (!disabled) setPreview(pointScore(n,event.clientX,event.currentTarget));}}>
      <Star className="rating-outline" size={size} aria-hidden="true"/>
      <span className="rating-fill" style={{width:`${Math.max(0,Math.min(1,shown-n+1))*size}px`}}>
        <Star size={size} fill="currentColor" aria-hidden="true"/>
      </span>
      {[n-1,n-.5,n].map((score,zone)=><button type="button" key={zone} className={`rating-zone zone-${zone}`}
        aria-label={`${label ? label+' ' : ''}별점 ${score}점`} aria-pressed={value===score} disabled={disabled}
        title={score ? `${score}점 · 다시 누르면 지우기` : '별점 지우기'}
        onPointerEnter={()=>setPreview(score)} onFocus={()=>setPreview(pressedScore.current ?? score)}
        onPointerDown={event=>{pressedScore.current=pointScore(n,event.clientX,event.currentTarget.parentElement!);}}
        onPointerCancel={()=>{pressedScore.current=null;}}
        onClick={event=>{const chosen=event.detail===0 ? score : pressedScore.current ?? score; pressedScore.current=null; change(chosen);}}/>)
      }
    </span>)}
    {showScore && <small>{shown || 0}점</small>}
  </div>;
}
