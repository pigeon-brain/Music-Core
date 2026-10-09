import type {PlaybackState} from './types';

export type PreparedNext = {token:string;command_id:string;expected_version:number;transport_revision:number;
  from_playback_id:string;playback_id:string;entry_id:string;expires_in:number;url:string;sha256:string};

/** One server-selected occurrence; never guess the next item from album/asset IDs. */
export class PreparedTransition {
  readonly deadline:number;
  request:Record<string,unknown>|null=null;
  constructor(readonly next:PreparedNext,readonly generation:number,started:number) {
    this.deadline=started+next.expires_in*1000;
  }
  valid(state:PlaybackState,now=performance.now()) {
    return now<this.deadline&&state.version===this.next.expected_version&&
      state.transport_revision===this.next.transport_revision&&state.playback_id===this.next.from_playback_id&&
      state.output.generation===this.generation&&state.desired_state==='playing';
  }
  adopted(state:PlaybackState) {
    return state.playback_id===this.next.playback_id&&state.current_entry_id===this.next.entry_id&&state.output.generation===this.generation;
  }
  body(token:string,sequence:()=>number,position:number) {
    // Reuse every field after a lost response, including command ID and report sequence.
    return this.request??={generation:this.generation,lease_token:token,command_id:this.next.command_id,
      expected_version:this.next.expected_version,prepared_token:this.next.token,sequence:sequence(),
      previous_position:Math.max(0,position),position:0};
  }
}
