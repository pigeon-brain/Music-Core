class ScreenAwake {
  constructor(window,power){
    this.window=window;this.power=power;this.id=null;
    for(const event of ['hide','minimize','closed'])window.on(event,()=>this.release());
    window.webContents.on('render-process-gone',()=>this.release());
    window.webContents.on('did-start-navigation',(_e,_u,inPlace,mainFrame)=>{if(mainFrame&&!inPlace)this.release();});
  }
  release(){if(this.id!==null){this.power.stop(this.id);this.id=null;}}
  set(active){
    if(typeof active!=='boolean')throw Error('화면 유지 설정을 확인하세요.');
    if(!active||this.window.isDestroyed()||!this.window.isVisible()||this.window.isMinimized()){this.release();return {active:false};}
    if(this.id===null)this.id=this.power.start('prevent-display-sleep');return {active:true};
  }
}
module.exports={ScreenAwake};
