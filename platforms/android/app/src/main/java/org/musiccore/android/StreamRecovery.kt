package org.musiccore.android

import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.HttpDataSource
import androidx.media3.exoplayer.upstream.DefaultLoadErrorHandlingPolicy
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import kotlinx.coroutines.CancellationException
import java.io.IOException
import javax.net.ssl.SSLException

/** Retry transport failures, never permission, TLS, missing-file or decoder failures. */
@UnstableApi
object StreamFailure {
    private fun causes(error:Throwable)=generateSequence(error) {it.cause}.take(16).toList()
    fun transient(error:Throwable):Boolean {
        val chain=causes(error)
        if(chain.any {it is SSLException}) return false
        val http=chain.filterIsInstance<HttpDataSource.InvalidResponseCodeException>().firstOrNull()
        if(http!=null) return http.responseCode in listOf(408,429,500,502,503,504)
        val playback=error as? PlaybackException ?: return false
        return playback.errorCode in listOf(PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED,
            PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT)
    }
    fun category(error:PlaybackException):String = when(error.errorCode) {
        PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED,PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT -> "network"
        PlaybackException.ERROR_CODE_IO_BAD_HTTP_STATUS -> if(transient(error)) "network" else "file_unavailable"
        PlaybackException.ERROR_CODE_IO_FILE_NOT_FOUND,PlaybackException.ERROR_CODE_IO_NO_PERMISSION,
        PlaybackException.ERROR_CODE_IO_READ_POSITION_OUT_OF_RANGE -> "file_unavailable"
        PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED,PlaybackException.ERROR_CODE_DECODING_FORMAT_UNSUPPORTED,
        PlaybackException.ERROR_CODE_DECODING_FORMAT_EXCEEDS_CAPABILITIES -> "media_unsupported"
        in 3000..5999 -> "decode"
        else -> "unknown"
    }
}

/** Keep Media3's normal loader policy, but do not repeatedly request permanent HTTP/TLS failures. */
@UnstableApi
class CoreLoadErrorPolicy:DefaultLoadErrorHandlingPolicy() {
    override fun getRetryDelayMsFor(info:LoadErrorHandlingPolicy.LoadErrorInfo):Long {
        val chain=generateSequence<Throwable>(info.exception) {it.cause}.take(16).toList()
        if(chain.any {it is SSLException} || (chain.any {it is HttpDataSource.InvalidResponseCodeException} && !StreamFailure.transient(info.exception)))
            return C.TIME_UNSET
        return super.getRetryDelayMsFor(info)
    }
}

/** Bounded recovery after Media3's own loader retries finish. Called on the player thread. */
@UnstableApi
class StreamRecovery(private val now:()->Long={SystemClock.elapsedRealtime()}) {
    private var epoch=0
    private var attempts=0
    private var retryAt:Long?=null
    private var healthyAt:Long?=null
    var pending=false;private set
    fun reset() {epoch++;attempts=0;retryAt=null;healthyAt=null;pending=false}

    suspend fun recover(player:Player,manual:Boolean,allowed:()->Boolean,restartAtZero:()->Boolean={false},preserveQueue:Boolean=false,reload:suspend()->MediaItem?):Boolean {
        val failure=player.playerError
        if(failure==null) {
            pending=false;retryAt=null
            if(player.isPlaying) {
                if(healthyAt==null) healthyAt=now()
                if(now()-healthyAt!!>=30000) attempts=0
            } else healthyAt=null
            return false
        }
        healthyAt=null
        if(!allowed() || !player.playWhenReady) {pending=false;retryAt=null;return false}
        if(manual) {attempts=0;retryAt=null}
        if(!manual && (!StreamFailure.transient(failure) || attempts>=3)) {pending=false;return false}
        if(!manual) {
            if(retryAt==null) retryAt=now()+(1000L shl attempts)
            pending=true
            if(now()<retryAt!!) return true
        }
        val captured=epoch
        val position=player.currentPosition.coerceAtLeast(0)
        attempts++;retryAt=null;pending=true
        try {
            // The caller refreshes authorization and reconciles the Core transport before returning.
            val item=reload()
            if(captured!=epoch || !allowed() || item==null || !player.playWhenReady) {
                if(captured==epoch) pending=false
                return false
            }
            if(preserveQueue){val index=player.currentMediaItemIndex;player.replaceMediaItem(index,item);player.seekTo(index,if(restartAtZero())0 else position)}
            else player.setMediaItem(item,if(restartAtZero()) 0 else position)
            player.prepare()
            player.playWhenReady=true
            pending=false
            return true
        } catch(cancelled:CancellationException) {if(captured==epoch) pending=false;throw cancelled}
          catch(failure:Exception) {
            if(captured!=epoch) return false
            val retryable=when(failure) {
                is CoreApi.Failure -> failure.status in listOf(408,429,500,502,503,504)
                is SSLException -> false
                is IOException -> true
                else -> false
            }
            pending=retryable && attempts<3 && allowed()
            if(!retryable) {pending=false;attempts=3;throw failure}
            return pending
        }
    }
}
