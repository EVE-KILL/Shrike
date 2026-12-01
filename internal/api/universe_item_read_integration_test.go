package api

import "testing"

func TestUniverseItemCachesFractionalLevelsAndMissingItems(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_item_levels_")
	reader := newCachedHomepageReader(pool, nil, newResponseCache(nil, 1<<20), "test")
	_, err := pool.Exec(ctx, `
		INSERT INTO inv_types(type_id,name) VALUES(92454,'Test item');
		INSERT INTO type_dogma_attributes(type_id,attribute_id,value) VALUES(92454,633,8.5),(92454,422,2);`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		item, found, err := reader.UniverseItem(ctx, 92454)
		if err != nil || !found || item.Item.MetaLevel != 8.5 || item.Item.TechLevel != 2 {
			t.Fatalf("read %d: levels %v/%v, found %t, err %v", i, item.Item.MetaLevel, item.Item.TechLevel, found, err)
		}
		_, found, err = reader.UniverseItem(ctx, 99)
		if err != nil || found {
			t.Fatalf("read %d: missing item found %t, err %v", i, found, err)
		}
		if i == 0 {
			if _, err := pool.Exec(ctx, "DELETE FROM type_dogma_attributes; INSERT INTO inv_types(type_id,name) VALUES(99,'New item')"); err != nil {
				t.Fatal(err)
			}
		}
	}
}
