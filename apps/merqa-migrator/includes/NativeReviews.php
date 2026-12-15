<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;

final class NativeReviews
{
    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        $rows=Export::rows("SELECT c.comment_ID AS id,c.comment_post_ID AS product_id,c.comment_content AS body,
            c.comment_approved AS moderation_state,c.comment_date_gmt AS created_at
            FROM $wpdb->comments c JOIN $wpdb->posts p ON p.ID=c.comment_post_ID
            WHERE c.comment_ID>%d AND p.post_type='product' AND c.comment_parent=0 AND c.comment_approved IN ('0','1')
            AND c.comment_type IN ('review','comment','') ORDER BY c.comment_ID LIMIT %d",$cursor,$size);
        foreach ($rows as &$row) {
            $meta=Export::meta($wpdb->commentmeta,'comment_id',(int)$row['id'],['rating','verified']);
            $row['rating']=isset($meta['rating'])?(int)$meta['rating']:null;
            $row['verified']=($meta['verified'] ?? '')==='1';
        }
        return $rows;
    }
}
