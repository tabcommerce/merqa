<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;

final class ContentPages
{
    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        $rows=Export::rows("SELECT ID AS id,post_type AS type,post_name AS slug,post_title AS title,
            post_content AS content,post_excerpt AS excerpt,post_parent AS parent_id,post_date_gmt AS published_at
            FROM $wpdb->posts WHERE ID>%d AND post_type IN ('page','post') AND post_status='publish'
            AND post_password='' ORDER BY ID LIMIT %d",$cursor,$size);
        foreach ($rows as &$row) {
            $id=(int)$row['id'];
            $row['path']=Export::path(get_permalink($id));
            $meta=Export::meta($wpdb->postmeta,'post_id',$id,[...Export::SEO,'_wp_page_template','_thumbnail_id']);
            $row['template']=$meta['_wp_page_template'] ?? null;
            $row['image_id']=(int)($meta['_thumbnail_id'] ?? 0);
            $row['seo']=array_intersect_key($meta,array_flip(Export::SEO));
        }
        return $rows;
    }
}
