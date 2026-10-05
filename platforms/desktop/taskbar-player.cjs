const path=require('node:path');
const THUMBNAIL=0x0323,LIVE_PREVIEW=0x0326;
const BUTTON_RETRY_DELAYS=[100,250,500,1000,2000];
const commands=new Set(['previous','play','pause','next']);
function cleanState(value={}){
  const text=name=>typeof value[name]==='string'?value[name].replace(/[\u0000-\u001f]/g,' ').slice(0,240):'';
  return {title:text('title'),artist:text('artist'),key:text('key'),playing:value.playing===true,enabled:value.enabled===true};
}
class TaskbarPlayer {
  constructor(window,nativeImage,{platform=process.platform,adapter}={}){
    this.window=window;this.nativeImage=nativeImage;this.state=cleanState();this.sequence=0;this.latest=0;this.timer=null;this.active=false;
    this.buttonTimer=null;this.shellTimer=null;this.buttonAttempt=0;this.buttonsAvailable=false;this.disposed=false;
    if(platform!=='win32')return;
    try{this.adapter=adapter||require('./native/taskbar-preview.node');}catch{this.adapter=null;}
    this.icons=Object.fromEntries(['previous','play','pause','next'].map(name=>[name,nativeImage.createFromPath(path.join(__dirname,'taskbar-icons',name+'.png'))]));
    if(this.adapter?.toolbarMessage&&this.adapter?.restoreToolbar){
      const message=this.adapter.toolbarMessage();
      if(message>=0xc000&&message<=0xffff)window.hookWindowMessage(message,()=>this.shellCreated());
    }
    if(this.adapter){
      window.hookWindowMessage(THUMBNAIL,(_w,l)=>{
        const packed=l.readUInt32LE(0),width=packed>>>16,height=packed&0xffff;
        if(this.active&&width&&height)this.request(width,height);
      });
      window.hookWindowMessage(LIVE_PREVIEW,()=>void this.peek());
    }
    // The initially visible BrowserWindow can be shown before this adapter is
    // constructed. Register again when its first page and shell surface are ready.
    for(const event of ['ready-to-show','show','restore'])window.on(event,()=>this.refreshButtons());
    window.webContents.on('did-finish-load',()=>this.refreshButtons());
    window.on('closed',()=>this.dispose());
    window.webContents.on('render-process-gone',()=>this.reset());
    this.buttons();
  }
  buttons(){
    if(!this.icons||this.disposed||this.window.isDestroyed())return false;
    const current=this.state;
    const toggle=current.playing?'pause':'play';
    const labels={previous:'이전 곡',play:'재생',pause:'일시정지',next:'다음 곡'};
    const buttons=['previous',toggle,'next'].map(action=>({
      tooltip:labels[action],icon:this.icons[action],flags:current.enabled?[]:['disabled'],
      click:()=>{
        // A failed shell update can leave an older callback installed. Resolve
        // the play/pause action from the current state even in that case.
        const command=action==='play'||action==='pause'?(this.state.playing?'pause':'play'):action;
        if(!this.disposed&&!this.window.isDestroyed()&&this.state.enabled&&commands.has(command))this.window.webContents.send('music-core-taskbar-command',command);
      }
    }));
    try{this.buttonsAvailable=this.window.setThumbarButtons(buttons)===true;}catch{this.buttonsAvailable=false;}
    // Electron reports a failed shell registration with false. Keep the latest
    // state and retry briefly. Shell surface recreation additionally needs the
    // registration reset in shellCreated; Update alone cannot recover a failed Add.
    if(this.buttonsAvailable){clearTimeout(this.buttonTimer);this.buttonTimer=null;this.buttonAttempt=0;}
    else if(!this.buttonTimer&&this.buttonAttempt<BUTTON_RETRY_DELAYS.length){
      this.buttonTimer=setTimeout(()=>{this.buttonTimer=null;this.buttons();},BUTTON_RETRY_DELAYS[this.buttonAttempt++]);
    }
    return this.buttonsAvailable;
  }
  refreshButtons(){
    clearTimeout(this.buttonTimer);this.buttonTimer=null;this.buttonAttempt=0;
    return this.buttons();
  }
  shellCreated(){
    if(this.disposed||this.window.isDestroyed())return;
    clearTimeout(this.shellTimer);clearTimeout(this.buttonTimer);this.buttonTimer=null;
    this.buttonsAvailable=false;
    // Leave the Windows message handler before resetting Electron's cached
    // registration. Coalesce shell messages and always use the latest state.
    this.shellTimer=setTimeout(()=>{
      this.shellTimer=null;if(this.disposed||this.window.isDestroyed())return;
      try{this.adapter.restoreToolbar(this.window.getNativeWindowHandle());}catch{/* Normal registration still reports failure and retries. */}
      this.refreshButtons();
    },100);
  }
  update(value){
    const next=cleanState(value),changed=JSON.stringify(next)!==JSON.stringify(this.state);
    this.state=next;
    if(!next.playing){clearTimeout(this.timer);this.timer=null;}
    if(!this.icons||this.disposed||this.window.isDestroyed())return {available:false};
    this.buttons();
    this.window.setThumbnailToolTip(next.title?[next.title,next.artist].filter(Boolean).join(' — '):'Music Core');
    if(this.adapter&&!this.active){this.active=this.adapter.configure(this.window.getNativeWindowHandle(),true)>=0;}
    if(changed){this.latest=0;if(this.active)this.adapter.invalidate(this.window.getNativeWindowHandle());}
    return {available:this.buttonsAvailable};
  }
  request(maxWidth,maxHeight){
    if(this.window.isDestroyed()||!this.active)return;
    // A 2:1 card fits within the size DWM requests, including scaled displays.
    const scale=Math.min(1,maxWidth/360,maxHeight/180);
    const width=Math.max(1,Math.floor(360*scale)),height=Math.max(1,Math.floor(180*scale));
    const id=++this.sequence;this.latest=id;this.size={width,height};
    this.window.webContents.send('music-core-taskbar-request',{id,width,height});
    clearTimeout(this.timer);
    // No permanent polling. If the shell is no longer showing the thumbnail,
    // invalidation produces no new DWM request and the chain stops here.
    if(this.state.playing)this.timer=setTimeout(()=>{
      this.timer=null;if(this.active&&!this.window.isDestroyed())this.adapter.invalidate(this.window.getNativeWindowHandle());
    },1000);
  }
  respond(id,pixels){
    if(!this.active||id!==this.latest||!this.size||this.window.isDestroyed())return false;
    const {width,height}=this.size;
    if(!(pixels instanceof Uint8Array)||pixels.byteLength!==width*height*4)return false;
    return this.adapter.bitmap(this.window.getNativeWindowHandle(),width,height,Buffer.from(pixels),false)>=0;
  }
  async peek(){
    if(!this.active||this.window.isDestroyed()||this.peeking)return;
    this.peeking=true;
    const generation=this.sequence;
    try{
      // Preserve the normal full-window Aero Peek; capture only when requested.
      let image=await this.window.webContents.capturePage();
      if(!this.active||this.window.isDestroyed()||generation!==this.sequence||image.isEmpty())return;
      const size=image.getSize(),bounds=this.window.getContentBounds();
      const scale=Math.min(1,2048/size.width,2048/size.height,bounds.width/size.width,bounds.height/size.height);
      if(scale<1)image=image.resize({width:Math.max(1,Math.floor(size.width*scale)),height:Math.max(1,Math.floor(size.height*scale))});
      const {width,height}=image.getSize();
      this.adapter.bitmap(this.window.getNativeWindowHandle(),width,height,image.toBitmap(),true);
    }catch{/* DWM can cancel Peek while the capture is pending. */}
    finally{this.peeking=false;}
  }
  reset(){
    clearTimeout(this.timer);this.timer=null;this.latest=0;++this.sequence;this.state=cleanState();this.buttons();
    if(this.icons&&!this.window.isDestroyed())this.window.setThumbnailToolTip('Music Core');
    if(this.active&&!this.window.isDestroyed())this.adapter.configure(this.window.getNativeWindowHandle(),false);
    this.active=false;
  }
  dispose(){clearTimeout(this.timer);clearTimeout(this.buttonTimer);clearTimeout(this.shellTimer);this.timer=null;this.buttonTimer=null;this.shellTimer=null;this.active=false;this.latest=0;this.buttonsAvailable=false;this.disposed=true;}
}
module.exports={TaskbarPlayer,cleanState};
