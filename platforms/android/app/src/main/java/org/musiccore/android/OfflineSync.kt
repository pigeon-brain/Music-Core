package org.musiccore.android

import org.json.JSONObject

/** Shared by background work; account and exact-body acknowledgements fence delayed responses. */
internal object OfflineSync {
    suspend fun send(store:OfflineStore,progressSupported:Boolean=true,request:suspend (String,String,JSONObject?)->JSONObject={p,m,b->store.api.request(p,m,b,store.origin)}):Boolean {
        fun identity() {require(store.api.userId==store.user && store.api.base==store.origin) {"Core 계정이 바뀌었습니다."}}
        for(operation in store.pendingOutbox(progressSupported)) {
            identity()
            val id=operation.getString("id");val asset=operation.getString("asset_id");val body=operation.getJSONObject("body")
            try {
                when(operation.getString("kind")) {
                    "history"->request("/history","POST",body)
                    "history-progress"->request("/offline/history","POST",body)
                    "preferences"->{
                        request("/assets/$asset/preferences","PATCH",body);identity()
                        val latest=request("/assets/$asset/preferences","GET",null);identity()
                        store.cached(asset)?.let {track->
                            track.put("preferences",latest)
                            track.getJSONObject("metadata").put("favorite",latest.optBoolean("favorite")).put("rating",latest.optDouble("rating",0.0))
                            store.remember(track)
                        }
                    }
                    else->error("알 수 없는 동기화 종류")
                }
                identity()
                store.outboxAcknowledge(id,body)
            } catch(failure:CoreApi.Failure) {
                identity()
                if(failure.status in listOf(404,409,422)) store.outboxFailure(id,body,failure.message ?: "동기화 충돌") else throw failure
            }
        }
        return store.hasPendingOutbox(progressSupported)
    }
}
