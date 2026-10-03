package org.musiccore.android

import androidx.media3.common.SimpleBasePlayer
import androidx.media3.common.util.UnstableApi

/** Media3 setPlaylist(List) rebuilds a timeline and validates every UID. */
@UnstableApi
internal class PlayerTimeline {
    private var items:List<SimpleBasePlayer.MediaItemData>?=null
    private var base:SimpleBasePlayer.State?=null
    private var indices:Map<Any,Int> = emptyMap()
    fun builder(value:List<SimpleBasePlayer.MediaItemData>):SimpleBasePlayer.State.Builder {
        if(items !== value){
            base=SimpleBasePlayer.State.Builder().setPlaylist(value).build()
            indices=value.withIndex().associate {it.value.uid to it.index}
            items=value
        }
        return checkNotNull(base).buildUpon()
    }
    fun index(uid:Any?)=indices[uid] ?: 0
}
