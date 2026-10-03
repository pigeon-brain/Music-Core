export type ScreenStatus='off'|'waiting'|'active'|'unavailable';
export type ScreenLease={release:()=>Promise<unknown>;onRelease?:(listener:()=>void)=>void};
/** Serialize platform requests and release a late lease after pause or view disposal. */
export class ScreenAwake {
  private sources=new Map<symbol,boolean>();
  private lease:ScreenLease|null=null;
  private acquiring=false;
  private visible=true;
  private epoch=0;
  status:ScreenStatus='off';
  constructor(private acquire:()=>Promise<ScreenLease>,private changed:(status:ScreenStatus)=>void=()=>{}){}
  private wanted(){return this.visible&&[...this.sources.values()].some(Boolean);}
  private publish(status:ScreenStatus){if(this.status!==status){this.status=status;this.changed(status);}}
  set(id:symbol,value:boolean){this.sources.set(id,value);this.reconcile();}
  remove(id:symbol){this.sources.delete(id);this.reconcile();}
  visibility(visible:boolean){this.visible=visible;this.reconcile();}
  private reconcile(){
    if(!this.wanted()){
      ++this.epoch;const lease=this.lease;this.lease=null;this.publish('off');void lease?.release().catch(()=>{});return;
    }
    if(this.lease||this.acquiring)return;
    this.acquiring=true;const epoch=this.epoch;this.publish('waiting');
    void this.acquire().then(async lease=>{
      if(epoch!==this.epoch||!this.wanted()){await lease.release();return;}
      this.lease=lease;this.publish('active');lease.onRelease?.(()=>{if(this.lease===lease){this.lease=null;this.publish(this.wanted()?'unavailable':'off');}});
    }).catch(()=>{if(epoch===this.epoch&&this.wanted())this.publish('unavailable');}).finally(()=>{
      this.acquiring=false;
      // Retry only a superseded request, never loop on power-policy rejection.
      if(epoch!==this.epoch&&this.wanted())this.reconcile();
    });
  }
}
