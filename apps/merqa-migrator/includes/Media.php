<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;

final class Media
{
    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        $public="p.post_status='publish' AND p.post_password='' AND (p.post_type IN ('product','page','post')
            OR (p.post_type='product_variation' AND EXISTS (SELECT 1 FROM $wpdb->posts parent WHERE parent.ID=p.post_parent
                AND parent.post_type='product' AND parent.post_status='publish' AND parent.post_password='')))";
        $uploads=wp_get_upload_dir();
        $mediaBase=rtrim($uploads['baseurl'],'/').'/';
        $rows=Export::rows("SELECT a.ID AS id,a.post_title AS title,a.post_mime_type AS mime_type
            FROM $wpdb->posts a WHERE a.ID>%d AND a.post_type='attachment' AND a.post_status IN ('inherit','publish')
            AND a.post_password='' AND (a.post_parent=0 OR EXISTS (SELECT 1 FROM $wpdb->posts p WHERE p.ID=a.post_parent AND $public))
            AND (EXISTS (SELECT 1 FROM $wpdb->posts p WHERE $public AND (p.post_content REGEXP CONCAT('wp-image-',a.ID,'([^0-9]|$)')
                OR p.post_content REGEXP CONCAT('<!-- wp:(file|image|audio|video|media-text) [^{]*[{][^}]*\"(id|mediaId)\":[ ]*',a.ID,'([^0-9]|$)')))
            OR EXISTS (SELECT 1 FROM $wpdb->postmeta f JOIN $wpdb->posts p ON $public
                WHERE f.post_id=a.ID AND f.meta_key='_wp_attached_file' AND f.meta_value<>''
                AND (INSTR(p.post_content,CONCAT(CHAR(34),%s,f.meta_value,CHAR(34)))>0
                    OR INSTR(p.post_content,CONCAT(CHAR(39),%s,f.meta_value,CHAR(39)))>0))
            OR EXISTS (SELECT 1 FROM $wpdb->postmeta m JOIN $wpdb->posts p ON p.ID=m.post_id WHERE $public AND
                ((m.meta_key='_thumbnail_id' AND m.meta_value=CAST(a.ID AS CHAR))
                OR (m.meta_key='_product_image_gallery' AND FIND_IN_SET(a.ID,m.meta_value)>0)))
            OR EXISTS (SELECT 1 FROM $wpdb->termmeta m JOIN $wpdb->term_taxonomy t ON t.term_id=m.term_id
                WHERE t.taxonomy='product_cat' AND m.meta_key='thumbnail_id' AND m.meta_value=CAST(a.ID AS CHAR)))
            ORDER BY a.ID LIMIT %d",$cursor,$mediaBase,$mediaBase,$size);
        foreach ($rows as &$row) {
            $id=(int)$row['id'];
            $meta=Export::meta($wpdb->postmeta,'post_id',$id,['_wp_attached_file','_wp_attachment_image_alt','_wp_attachment_metadata']);
            $data=Export::decoded($meta['_wp_attachment_metadata'] ?? null);
            $row['url']=function_exists('wp_get_original_image_url') ? wp_get_original_image_url($id) : false;
            if (!$row['url']) $row['url']=wp_get_attachment_url($id);
            $row['filename']=basename($data['original_image'] ?? $meta['_wp_attached_file'] ?? '');
            $row['alt_text']=$meta['_wp_attachment_image_alt'] ?? '';
            foreach (['width','height','filesize'] as $field) $row[$field]=isset($data[$field])?(int)$data[$field]:null;
            if (function_exists('wp_get_original_image_path')) {
                $file=wp_get_original_image_path($id) ?: get_attached_file($id);
                $base=realpath(wp_get_upload_dir()['basedir']);
                $file=is_string($file) && !str_contains($file,'://') ? realpath($file) : false;
                if ($base && $file && str_starts_with($file,$base.DIRECTORY_SEPARATOR) && is_file($file)) {
                    $row['filesize']=filesize($file);
                    if (isset($data['original_image']) && ($dimensions=@getimagesize($file))) {
                        [$row['width'],$row['height']]=$dimensions;
                    }
                }
            }
        }
        return $rows;
    }
}
