package cache

// lruNode is a single element in the doubly-linked LRU list.
type lruNode struct {
	key        string
	prev, next *lruNode
}

// lruList is a doubly-linked list that tracks access recency for LRU eviction.
//
// The most-recently-used item sits immediately after the sentinel head and the
// least-recently-used item sits immediately before the sentinel tail. All
// operations are O(1).
//
// lruList is NOT safe for concurrent use on its own; the caller (memoryCache)
// must hold the appropriate mutex before calling any method.
type lruList struct {
	head, tail *lruNode // sentinel nodes; never removed
	size       int
}

// newLRUList creates an empty LRU list with initialised sentinels.
func newLRUList() *lruList {
	head := &lruNode{}
	tail := &lruNode{}
	head.next = tail
	tail.prev = head
	return &lruList{head: head, tail: tail}
}

// PushFront inserts a new node at the front (most-recently-used position) and
// returns the created node so the caller can store it for later O(1) access.
func (l *lruList) PushFront(key string) *lruNode {
	node := &lruNode{key: key}
	l.insertAfter(l.head, node)
	l.size++
	return node
}

// MoveToFront moves an existing node to the front of the list, marking it as
// most-recently-used.
func (l *lruList) MoveToFront(node *lruNode) {
	if node == nil {
		return
	}
	l.detach(node)
	l.insertAfter(l.head, node)
}

// RemoveBack removes and returns the key of the least-recently-used node
// (the node immediately before the tail sentinel). If the list is empty an
// empty string is returned.
func (l *lruList) RemoveBack() string {
	if l.size == 0 {
		return ""
	}
	node := l.tail.prev
	if node == l.head {
		return ""
	}
	l.detach(node)
	l.size--
	return node.key
}

// Remove detaches a node from the list.
func (l *lruList) Remove(node *lruNode) {
	if node == nil {
		return
	}
	l.detach(node)
	l.size--
}

// Len returns the number of (non-sentinel) nodes in the list.
func (l *lruList) Len() int {
	return l.size
}

// insertAfter places node immediately after after.
func (l *lruList) insertAfter(after, node *lruNode) {
	node.prev = after
	node.next = after.next
	after.next.prev = node
	after.next = node
}

// detach unlinks node from the list without updating the size counter.
func (l *lruList) detach(node *lruNode) {
	if node.prev != nil {
		node.prev.next = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	}
	node.prev = nil
	node.next = nil
}
