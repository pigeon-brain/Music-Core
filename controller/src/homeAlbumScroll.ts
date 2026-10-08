// Scoped native scroll enhancement; no React state, content clones, or timers.
// API contracts reviewed in W3C Pointer Events4 WD2026-08-26:
// https://www.w3.org/TR/2026/WD-pointerevents4-20260826/
// Click/capture: sections3.3.12/8; native touch:7; wheel units/cancelability:12.
const DRAG_THRESHOLD = 6;
const COAST_TAU = 95, COAST_LIMIT = 260, DRAG_SPEED = 1.8; // ms, px/ms
const WHEEL_TAU = 55, WHEEL_LIMIT = 320, WHEEL_SPEED = 3.2;

type Drag = {id:number;startX:number;startY:number;x:number;time:number;velocity:number;active:boolean};

// Integrate the speed-capped exponential exactly across elapsed time, including
// its transition from linear travel to decay; results do not depend on frame rate.
function wheelStep(distance:number,elapsed:number) {
  const amount=Math.abs(distance);
  const linear=Math.min(elapsed,Math.max(0,(amount-WHEEL_SPEED*WHEEL_TAU)/WHEEL_SPEED));
  return Math.sign(distance)*(WHEEL_SPEED*linear+(amount-WHEEL_SPEED*linear)*(1-Math.exp(-(elapsed-linear)/WHEEL_TAU)));
}

export function installHomeAlbumScroll(row:HTMLDivElement) {
  // A phone needs only the browser's native, compositor-driven touch scrolling.
  if(window.matchMedia('(hover: none) and (pointer: coarse)').matches)return()=>{};
  const reduced=window.matchMedia('(prefers-reduced-motion: reduce)');
  let frame=0,mode:'wheel'|'coast'|null=null,target=0,velocity=0,lastFrame=0,deadline=0;
  let drag:Drag|null=null,blockedClick:{id:number;time:number}|null=null;
  const maximum=()=>Math.max(0,row.scrollWidth-row.clientWidth);
  const bounded=(value:number)=>Math.max(0,Math.min(maximum(),value));
  const stopMotion=()=>{if(frame)cancelAnimationFrame(frame);frame=0;mode=null;velocity=0;};

  function tick(now:number) {
    frame=0;
    if(!mode||document.hidden){stopMotion();return;}
    const elapsed=Math.max(0,Math.min(now,deadline)-lastFrame);
    lastFrame=now;
    const before=bounded(row.scrollLeft);
    if(mode==='wheel') {
      target=bounded(target);
      row.scrollLeft=bounded(before+wheelStep(target-before,elapsed));
      if(Math.abs(target-row.scrollLeft)<.5||now>=deadline) {
        row.scrollLeft=target;stopMotion();return;
      }
    } else {
      const decay=Math.exp(-elapsed/COAST_TAU);
      const step=velocity*COAST_TAU*(1-decay);
      row.scrollLeft=bounded(before+step);
      velocity*=decay;
      if(Math.abs(row.scrollLeft-before-step)>.5||(velocity<0&&row.scrollLeft<=0)||(velocity>0&&row.scrollLeft>=maximum())||Math.abs(velocity)<.02||now>=deadline) {
        stopMotion();return;
      }
    }
    frame=requestAnimationFrame(tick);
  }

  function animate(next:'wheel'|'coast',now:number) {
    mode=next;lastFrame=now;
    if(!frame)frame=requestAnimationFrame(tick);
  }

  function finishDrag() {
    const previous=drag;drag=null;
    window.removeEventListener('pointermove',move);
    window.removeEventListener('pointerup',up);
    window.removeEventListener('pointercancel',cancelPointer);
    row.classList.remove('is-dragging');
    if(previous?.active) {
      // Keep this gesture's click marker through implicit lostpointercapture.
      // A new pointerdown clears it; keyboard activation never matches it.
      blockedClick={id:previous.id,time:performance.now()};
      try {if(row.hasPointerCapture(previous.id))row.releasePointerCapture(previous.id);}
      catch { /* The pointer may already be inactive or the row detached. */ }
    }
    return previous;
  }

  function cancelInput() {stopMotion();finishDrag();}

  function wheel(event:WheelEvent) {
    // Do not run a second animation over browser trackpad inertia/zoom/Shift scrolling.
    if(event.ctrlKey||event.metaKey||event.shiftKey||event.deltaX!==0||!event.deltaY||!event.cancelable) {
      cancelInput();return;
    }
    if(document.hidden)return;
    const delta=event.deltaY*(event.deltaMode===1?16:event.deltaMode===2?row.clientWidth:1);
    const current=bounded(row.scrollLeft);
    const ahead=Math.min(360,row.clientWidth*.8);
    const amount=Math.max(-ahead,Math.min(ahead,delta));
    if(Math.abs(bounded(current+amount)-current)<.5) {
      // No overflow, or this input points beyond the edge: let the page scroll.
      cancelInput();return;
    }
    event.preventDefault();
    finishDrag();
    const now=performance.now();
    // Reversing direction starts from the visible position, avoiding queued travel
    // in the previous direction. Repeated input keeps updating the pending target.
    const base=mode==='wheel'&&Math.sign(target-current)===Math.sign(amount)?target:current;
    target=bounded(Math.max(current-ahead,Math.min(current+ahead,base+amount)));
    if(reduced.matches){stopMotion();row.scrollLeft=target;return;}
    deadline=now+WHEEL_LIMIT;
    if(mode!=='wheel')animate('wheel',now);
    else if(!frame)frame=requestAnimationFrame(tick);
  }

  function down(event:PointerEvent) {
    cancelInput();blockedClick=null;
    // Touch and pen use native scrolling, including browser gesture cancellation.
    if(event.pointerType!=='mouse'||event.button!==0||!event.isPrimary||!maximum()||document.hidden)return;
    const bounds=row.getBoundingClientRect();
    // A press on the native scrollbar must retain its thumb/page behavior.
    if(event.clientY>=bounds.top+row.clientTop+row.clientHeight||event.clientX>=bounds.left+row.clientLeft+row.clientWidth)return;
    drag={id:event.pointerId,startX:event.clientX,startY:event.clientY,x:event.clientX,time:performance.now(),velocity:0,active:false};
    window.addEventListener('pointermove',move,{passive:false});
    window.addEventListener('pointerup',up);
    window.addEventListener('pointercancel',cancelPointer);
    // No preventDefault/capture here: the original button receives focus/click.
  }

  function move(event:PointerEvent) {
    if(!drag||event.pointerId!==drag.id)return;
    if(!(event.buttons&1)){cancelInput();return;}
    if(!drag.active) {
      const horizontal=Math.abs(event.clientX-drag.startX),vertical=Math.abs(event.clientY-drag.startY);
      if(vertical>=DRAG_THRESHOLD&&vertical>horizontal){finishDrag();return;}
      if(horizontal<DRAG_THRESHOLD)return;
      try {row.setPointerCapture(drag.id);}
      catch {finishDrag();return;}
      drag.active=true;row.classList.add('is-dragging');
    }
    event.preventDefault();
    const now=performance.now(),elapsed=Math.max(1,now-drag.time);
    const before=bounded(row.scrollLeft),step=drag.x-event.clientX;
    row.scrollLeft=bounded(before+step);
    const travelled=row.scrollLeft-before;
    const speed=Math.max(-DRAG_SPEED,Math.min(DRAG_SPEED,travelled/elapsed));
    drag.velocity+= (speed-drag.velocity)*(1-Math.exp(-elapsed/35));
    if(Math.abs(travelled-step)>.5)drag.velocity=0;
    drag.x=event.clientX;drag.time=now;
  }

  function up(event:PointerEvent) {
    if(!drag||event.pointerId!==drag.id)return;
    const now=performance.now(),previous=finishDrag();
    if(!previous?.active||reduced.matches||document.hidden||now-previous.time>80||Math.abs(previous.velocity)<.02)return;
    velocity=previous.velocity*Math.exp(-(now-previous.time)/35);
    if(Math.abs(velocity)<.02)return;
    deadline=now+COAST_LIMIT;animate('coast',now);
  }

  function cancelPointer(event:PointerEvent) {
    if(drag?.id===event.pointerId)cancelInput();
  }

  function click(event:MouseEvent) {
    if(!blockedClick||event.detail===0||performance.now()-blockedClick.time>500)return;
    if(event instanceof PointerEvent&&(event.pointerType!=='mouse'||event.pointerId!==blockedClick.id))return;
    blockedClick=null;event.preventDefault();event.stopImmediatePropagation();
  }

  function imageDrag(event:DragEvent) {
    if(event.target instanceof HTMLImageElement)event.preventDefault();
  }

  function visibility() {if(document.hidden){cancelInput();blockedClick=null;}}
  function blur() {cancelInput();blockedClick=null;}
  function keyboard() {cancelInput();blockedClick=null;}
  function focus() {stopMotion();}
  function motionPreference() {
    if(!reduced.matches)return;
    if(mode==='wheel')row.scrollLeft=bounded(target);
    stopMotion();
  }

  row.addEventListener('wheel',wheel,{passive:false});
  row.addEventListener('pointerdown',down);
  row.addEventListener('lostpointercapture',cancelPointer);
  row.addEventListener('click',click,true);
  row.addEventListener('dragstart',imageDrag);
  row.addEventListener('keydown',keyboard);
  row.addEventListener('focusin',focus);
  document.addEventListener('visibilitychange',visibility);
  window.addEventListener('blur',blur);
  reduced.addEventListener('change',motionPreference);
  return()=>{
    cancelInput();blockedClick=null;
    row.removeEventListener('wheel',wheel);
    row.removeEventListener('pointerdown',down);
    row.removeEventListener('lostpointercapture',cancelPointer);
    row.removeEventListener('click',click,true);
    row.removeEventListener('dragstart',imageDrag);
    row.removeEventListener('keydown',keyboard);
    row.removeEventListener('focusin',focus);
    document.removeEventListener('visibilitychange',visibility);
    window.removeEventListener('blur',blur);
    reduced.removeEventListener('change',motionPreference);
  };
}
