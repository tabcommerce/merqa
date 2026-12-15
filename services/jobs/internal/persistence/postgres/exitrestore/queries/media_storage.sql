-- name: RestoreMediaStorage :exec
INSERT INTO public.media_storage_settings
SELECT singleton,revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state,copy_cursor,copy_epoch,previous,verified_at FROM jsonb_populate_recordset(NULL::public.media_storage_settings,@settings::jsonb);
