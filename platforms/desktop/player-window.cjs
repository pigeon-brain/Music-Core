// Resize the existing WebContents; a mini player must never create another audio output.
const sizes={cover:[360,610],compact:[370,340],wide:[720,340]};
class PlayerWindow {
  constructor(window,screen){this.window=window;this.screen=screen;this.saved=null;this.mode='full';}
  set({mode,alwaysOnTop=false}={}){
    if(!['full',...Object.keys(sizes)].includes(mode)||typeof alwaysOnTop!=='boolean')throw Error('잘못된 재생 창 설정');
    const w=this.window;
    if(w.isDestroyed())return {mode:'full',alwaysOnTop:false};
    if(mode==='full'){
      if(this.saved){
        const saved=this.saved;this.saved=null;
        w.setAlwaysOnTop(false);w.setMinimumSize(450,540);
        this.resize(this.fit(saved.bounds));
        if(saved.maximized)w.maximize();
        if(saved.fullscreen)w.setFullScreen(true);
      }
    }else{
      if(!this.saved){this.saved={bounds:w.isMaximized()||w.isFullScreen()?w.getNormalBounds():w.getBounds(),maximized:w.isMaximized(),fullscreen:w.isFullScreen()};w.setFullScreen(false);w.unmaximize();}
      w.setMinimumSize(mode==='wide'?560:300,mode==='cover'?440:280);
      if(mode!==this.mode){const [width,height]=sizes[mode];this.resize(this.fit({...w.getBounds(),width,height}));}
      w.setAlwaysOnTop(alwaysOnTop);
    }
    this.mode=mode;
    return {mode,alwaysOnTop:w.isAlwaysOnTop()};
  }
  fit(bounds){
    const area=this.screen.getDisplayMatching(bounds).workArea;
    const width=Math.min(bounds.width,area.width),height=Math.min(bounds.height,area.height);
    return {width,height,x:Math.max(area.x,Math.min(bounds.x,area.x+area.width-width)),y:Math.max(area.y,Math.min(bounds.y,area.y+area.height-height))};
  }
  resize(bounds){
    this.window.setBounds(bounds);
    // Fractional Windows display scaling can round the outer frame upward on
    // every restore. Compensate once so repeated mini/full switches do not grow it.
    const actual=this.window.getBounds(),dw=actual.width-bounds.width,dh=actual.height-bounds.height;
    if((dw||dh)&&Math.abs(dw)<=4&&Math.abs(dh)<=4)this.window.setBounds({...bounds,width:bounds.width-dw,height:bounds.height-dh});
  }
}
module.exports={PlayerWindow};
